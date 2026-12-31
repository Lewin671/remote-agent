package antigravity

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"google.golang.org/protobuf/proto"
)

// Allowed effort levels for Antigravity models.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

// EffortOrder maps effort names to sort order.
var effortOrder = map[string]int{
	"low":    1,
	"medium": 2,
	"high":   3,
	"xhigh":  4,
	"max":    5,
}

// CheckEffort verifies that effort is one of the supported levels.
func CheckEffort(effort string) error {
	if effort == "" || slices.Contains(efforts, effort) {
		return nil
	}
	return fmt.Errorf("unknown effort %q", effort)
}

// spinnerLineRE matches terminal spinner output like "⠋ Fetching available models...".
var modelIDRE = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9.]+)+$`)

// ParseModels parses the stdout of `agy models` into grouped ModelInfo entries.
// Lines formatted as "<id> <DisplayName>" (e.g. "gemini-3.8-flash-low Gemini 3.8 Flash (Low)")
// are parsed and grouped by their base ID (e.g. "gemini-3.8-flash").
func ParseModels(output string) ([]*pb.ModelInfo, error) {
	type modelGroup struct {
		displayName string
		efforts     []string
	}

	var order []string
	groups := make(map[string]*modelGroup)

	lines := strings.Split(output, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(agent.StripANSI(line))
		if line == "" || strings.Contains(line, "Fetching") || strings.Contains(line, "available models") {
			continue
		}
		// Split ID and display name by whitespace
		fields := strings.Fields(line)
		if len(fields) < 1 {
			continue
		}
		rawID := fields[0]
		if !modelIDRE.MatchString(rawID) {
			continue
		}
		rawName := ""
		if len(fields) > 1 {
			rawName = strings.TrimSpace(line[len(rawID):])
		}

		baseID, effort := splitModelEffort(rawID)
		displayName := cleanDisplayName(rawName, effort)
		if displayName == "" {
			displayName = formatDefaultName(baseID)
		}

		g, exists := groups[baseID]
		if !exists {
			g = &modelGroup{
				displayName: displayName,
			}
			groups[baseID] = g
			order = append(order, baseID)
		}

		if effort != "" && !slices.Contains(g.efforts, effort) {
			g.efforts = append(g.efforts, effort)
		}
	}

	if len(order) == 0 {
		return nil, fmt.Errorf("no models found in output")
	}

	result := make([]*pb.ModelInfo, 0, len(order))
	for _, baseID := range order {
		g := groups[baseID]
		// Sort efforts canonically: low, medium, high, xhigh, max
		sortEfforts(g.efforts)

		defaultEffort := ""
		if slices.Contains(g.efforts, "medium") {
			defaultEffort = "medium"
		} else if len(g.efforts) > 0 {
			defaultEffort = g.efforts[0]
		}

		info := &pb.ModelInfo{
			Slug:          baseID,
			DisplayName:   g.displayName,
			Efforts:       g.efforts,
			DefaultEffort: defaultEffort,
		}
		result = append(result, info)
	}

	return result, nil
}

func splitModelEffort(rawID string) (baseID, effort string) {
	for _, eff := range efforts {
		suffix := "-" + eff
		if strings.HasSuffix(rawID, suffix) {
			return strings.TrimSuffix(rawID, suffix), eff
		}
	}
	return rawID, ""
}

func cleanDisplayName(rawName, effort string) string {
	if rawName == "" {
		return ""
	}
	// Strip an effort suffix such as " (Low)" or " (XHigh)" if present
	for _, eff := range efforts {
		if idx := indexFold(rawName, "("+eff+")"); idx >= 0 {
			rawName = strings.TrimSpace(rawName[:idx])
			break
		}
	}
	return strings.TrimSpace(rawName)
}

// indexFold is strings.Index ignoring the case of the ASCII sub. It searches s
// itself: an offset into a lowercased copy need not be one into s.
func indexFold(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}

func formatDefaultName(baseID string) string {
	parts := strings.Split(baseID, "-")
	for i, part := range parts {
		if strings.EqualFold(part, "gpt") {
			parts[i] = "GPT"
		} else if strings.EqualFold(part, "oss") {
			parts[i] = "OSS"
		} else if len(part) > 0 {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, " ")
}

func sortEfforts(effs []string) {
	slices.SortFunc(effs, func(a, b string) int {
		return effortOrder[a] - effortOrder[b]
	})
}

type modelFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	resp    *pb.ListModelsResponse
	aliases map[string]string
	err     error
}

// ModelCache caches `agy models` output in memory.
type ModelCache struct {
	mu         sync.Mutex
	cached     *pb.ListModelsResponse
	rawAliases map[string]string
	fetchedAt  time.Time
	ttl        time.Duration
	bin        string
	inflight   map[string]*modelFlight
}

func (mc *ModelCache) snapshot(bin string) (*pb.ListModelsResponse, map[string]string) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.cached == nil || mc.bin != bin {
		return nil, nil
	}
	return mc.cached, mc.rawAliases
}

// NewModelCache creates a ModelCache with the given TTL.
func NewModelCache(ttl time.Duration) *ModelCache {
	return &ModelCache{ttl: ttl}
}

// SupportsEffort reports whether model accepts --effort when known.
// Orchestrator models in Antigravity have no effort variants and silently fall
// back to another model if --effort is passed.
func (mc *ModelCache) SupportsEffort(bin, raw string) (supported, known bool) {
	if raw == "" {
		return false, false
	}
	if isOrchestratorRawName(raw) {
		return false, true
	}
	baseID, inlineEffort := splitModelEffort(raw)
	if isOrchestratorSlug(baseID) {
		return false, true
	}
	if inlineEffort != "" {
		return true, true
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.cached == nil || mc.bin != bin {
		return false, false
	}
	name := cleanDisplayName(raw, "")
	for _, model := range mc.cached.Models {
		if model.Slug == baseID || (name != "" && strings.EqualFold(name, model.DisplayName)) {
			return len(model.Efforts) > 0, true
		}
	}
	return false, false
}

// Resolve uses the CLI's actual catalog, without metadata I/O in the status
// callback. A display name is not a slug: punctuation differs by model family.
func (mc *ModelCache) Resolve(bin, raw string) string {
	if raw == "" {
		return ""
	}
	if modelIDRE.MatchString(raw) {
		id, _ := splitModelEffort(raw)
		return id
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.cached == nil || mc.bin != bin {
		return ""
	}
	name := cleanDisplayName(raw, "")
	id := ""
	for _, model := range mc.cached.Models {
		if strings.EqualFold(name, model.DisplayName) {
			if id != "" && id != model.Slug {
				return "" // Ambiguous names cannot select a launch identifier.
			}
			id = model.Slug
		}
		if model.Orchestrator != nil {
			for _, preset := range model.Orchestrator.Presets {
				if (preset.DisplayName != "" && strings.EqualFold(name, preset.DisplayName)) ||
					(preset.ShortName != "" && strings.EqualFold(name, fmt.Sprintf("Orchestrator (%s)", preset.ShortName))) {
					return preset.Slug
				}
			}
		}
	}
	if id != "" {
		return id
	}
	if alias, ok := mc.rawAliases[strings.ToLower(strings.TrimSpace(name))]; ok {
		return alias
	}
	if fbSlug := fallbackRoleSlug(name); fbSlug != "" {
		for _, model := range mc.cached.Models {
			if model.Slug == fbSlug {
				return model.Slug
			}
		}
	}
	return ""
}

// Get returns the cached models response if fresh, or coalesces concurrent
// refreshes for the same binary without holding mc.mu across subprocess I/O.
func (mc *ModelCache) Get(ctx context.Context, bin, version, defaultModel string, userOrch *orchestratorSetting, env []string) (*pb.ListModelsResponse, error) {
	return mc.getWithVersionFn(ctx, bin, func() string { return version }, defaultModel, userOrch, env)
}

func (mc *ModelCache) getWithVersionFn(ctx context.Context, bin string, versionFn func() string, defaultModel string, userOrch *orchestratorSetting, env []string) (*pb.ListModelsResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mc.mu.Lock()
	if mc.cached != nil && mc.bin == bin && time.Since(mc.fetchedAt) < mc.ttl {
		resp := modelResponse(mc.cached, defaultModel, userOrch, mc.rawAliases)
		mc.mu.Unlock()
		return resp, nil
	}
	if mc.inflight == nil {
		mc.inflight = map[string]*modelFlight{}
	}
	flight := mc.inflight[bin]
	if flight == nil {
		flightCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		flight = &modelFlight{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		mc.inflight[bin] = flight
		envCopy := append([]string(nil), env...)
		go func(f *modelFlight) {
			defer close(f.done)
			defer f.cancel()
			cmd := exec.CommandContext(flightCtx, bin, "models")
			cmd.Env = envCopy
			cmd.WaitDelay = time.Second
			out, err := cmd.Output()
			var resp *pb.ListModelsResponse
			var aliases map[string]string
			if err != nil {
				err = fmt.Errorf("agy models: %w", err)
			} else {
				var rawModels []*pb.ModelInfo
				rawModels, err = ParseModels(string(out))
				if err == nil {
					version := ""
					if versionFn != nil {
						version = versionFn()
					}
					models, a := CollapseOrchestratorModels(rawModels, version)
					resp = &pb.ListModelsResponse{Models: models}
					aliases = a
				}
			}
			mc.mu.Lock()
			if mc.inflight[bin] == f {
				delete(mc.inflight, bin)
			}
			if err == nil {
				mc.cached = resp
				mc.rawAliases = aliases
				mc.fetchedAt = time.Now()
				mc.bin = bin
			}
			f.resp = resp
			f.aliases = aliases
			f.err = err
			mc.mu.Unlock()
		}(flight)
	} else {
		flight.waiters++
	}
	mc.mu.Unlock()

	select {
	case <-flight.done:
		mc.mu.Lock()
		flight.waiters--
		var resp *pb.ListModelsResponse
		err := flight.err
		if err != nil {
			if mc.cached != nil && mc.bin == bin {
				resp = modelResponse(mc.cached, defaultModel, userOrch, mc.rawAliases)
				err = nil
			}
		} else {
			resp = modelResponse(flight.resp, defaultModel, userOrch, flight.aliases)
		}
		mc.mu.Unlock()
		return resp, err
	case <-ctx.Done():
		mc.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			if mc.inflight[bin] == flight {
				delete(mc.inflight, bin)
			}
			flight.cancel()
		}
		mc.mu.Unlock()
		return nil, ctx.Err()
	}
}

func modelResponse(cached *pb.ListModelsResponse, defaultModel string, userOrch *orchestratorSetting, aliases map[string]string) *pb.ListModelsResponse {
	resp := proto.CloneOf(cached)
	baseDefault, _ := splitModelEffort(defaultModel)
	cleanedDefault := cleanDisplayName(defaultModel, "")
	for _, m := range resp.Models {
		if m.Orchestrator != nil {
			applyUserOrchestratorDefaults(m.Orchestrator, userOrch)
		}
		if m.Slug == baseDefault || (cleanedDefault != "" && strings.EqualFold(m.DisplayName, cleanedDefault)) {
			resp.DefaultModel = m.Slug
		}
	}
	if resp.DefaultModel == "" && cleanedDefault != "" {
		if fbSlug := fallbackRoleSlug(cleanedDefault); fbSlug != "" {
			for _, m := range resp.Models {
				if m.Slug == fbSlug {
					resp.DefaultModel = m.Slug
					break
				}
			}
		}
	}
	if resp.DefaultModel == "" && defaultModel != "" {
		// Map legacy or display-name orchestrator defaults (e.g. "Orchestrator (Carbon)"
		// or "gemini-pro-orchestrator") to the unified Orchestrator entry or preset.
		if aliasSlug, ok := aliases[strings.ToLower(strings.TrimSpace(cleanedDefault))]; ok && aliasSlug != "" {
			if m := findOrchestratorModel(resp.Models); m != nil {
				if m.Orchestrator != nil && m.Orchestrator.Mode == pb.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS {
					resp.DefaultModel = aliasSlug
				} else {
					resp.DefaultModel = m.Slug
				}
			}
		} else if isOrchestratorRawName(defaultModel) {
			if m := findOrchestratorModel(resp.Models); m != nil {
				if m.Orchestrator != nil && m.Orchestrator.Mode == pb.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS {
					for _, p := range m.Orchestrator.Presets {
						if p.Slug == baseDefault ||
							(p.DisplayName != "" && strings.EqualFold(cleanedDefault, p.DisplayName)) ||
							(p.ShortName != "" && strings.EqualFold(cleanedDefault, fmt.Sprintf("Orchestrator (%s)", p.ShortName))) {
							resp.DefaultModel = p.Slug
							break
						}
					}
				}
				if resp.DefaultModel == "" {
					resp.DefaultModel = m.Slug
				}
			}
		}
	}
	return resp
}
