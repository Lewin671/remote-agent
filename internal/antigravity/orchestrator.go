package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"google.golang.org/protobuf/proto"
)

const (
	orchestratorSlugPrefix    = "gemini-pro-orchestrator"
	orchestratorNeonSlug      = "gemini-pro-orchestrator-neon"
	orchestratorDisplayName   = "Orchestrator"
	orchestratorDefaultEffort = "high"
)

// Documented Antigravity Orchestrator role candidates (ordered as in `agy /model`).
// Intersected at runtime with the account's actual `agy models` output so accounts
// without specific 3P/Gemini families only see eligible models.
var (
	orchestratorPlannerOrder = []string{
		"gemini-4-neon",
		"gemini-4-carbon",
		"claude-opus-5-5",
	}
	orchestratorExecutorOrder = []string{
		"gemini-4-hydrogen",
		"gemini-4-neon",
		"claude-sonnet-5-5",
	}
	// Fallback display-name aliases covering both current ("Gemini Carbon") and
	// legacy ("Gemini 4 Carbon") formats. Runtime `agy models` display names
	// always take precedence; the first alias is used as the fallback display name.
	knownRoleDisplayAliases = map[string][]string{
		"gemini-4-neon":     {"Gemini Neon", "Gemini 4 Neon"},
		"gemini-4-carbon":   {"Gemini Carbon", "Gemini 4 Carbon"},
		"gemini-4-hydrogen": {"Gemini Hydrogen", "Gemini 4 Hydrogen"},
		"gemini-4-argon":    {"Gemini Argon", "Gemini 4 Argon"},
		"claude-opus-5-5":   {"Claude Opus 5.5"},
		"claude-sonnet-5-5": {"Claude Sonnet 5.5"},
	}
	orchestratorPresetByPlanner = map[string]string{
		"gemini-4-neon":   "gemini-pro-orchestrator-neon",
		"gemini-4-carbon": "gemini-pro-orchestrator",
		"gemini-4-argon":  "gemini-pro-orchestrator-argon",
	}
)

type orchestratorSetting struct {
	Planner  string `json:"planner,omitempty"`
	Executor string `json:"executor,omitempty"`
}

func isOrchestratorSlug(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), orchestratorSlugPrefix)
}

func isOrchestratorRawName(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if isOrchestratorSlug(trimmed) {
		return true
	}
	lower := strings.ToLower(trimmed)
	return lower == "orchestrator" || strings.HasPrefix(lower, "orchestrator (")
}

func nonEmptyOrchestratorSelection(sel *pb.OrchestratorSelection) *pb.OrchestratorSelection {
	if sel == nil {
		return nil
	}
	if strings.TrimSpace(sel.PlannerModel) == "" &&
		strings.TrimSpace(sel.PlannerEffort) == "" &&
		strings.TrimSpace(sel.ExecutorModel) == "" &&
		strings.TrimSpace(sel.ExecutorEffort) == "" {
		return nil
	}
	return &pb.OrchestratorSelection{
		PlannerModel:   strings.TrimSpace(sel.PlannerModel),
		PlannerEffort:  strings.ToLower(strings.TrimSpace(sel.PlannerEffort)),
		ExecutorModel:  strings.TrimSpace(sel.ExecutorModel),
		ExecutorEffort: strings.ToLower(strings.TrimSpace(sel.ExecutorEffort)),
	}
}

// versionAtLeast parses a semver string (e.g. "1.5.30" or "1.5.30-beta.1")
// and reports whether it is >= wantMajor.wantMinor.wantPatch.
func versionAtLeast(ver string, wantMajor, wantMinor, wantPatch int) bool {
	ver = strings.TrimSpace(strings.TrimPrefix(ver, "Antigravity CLI "))
	if ver == "" {
		return false
	}
	if i := strings.IndexAny(ver, "-+ \t\r\n"); i >= 0 {
		ver = ver[:i]
	}
	parts := strings.Split(ver, ".")
	if len(parts) < 2 {
		return false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	patch := 0
	if len(parts) >= 3 {
		patch, err = strconv.Atoi(parts[2])
		if err != nil {
			return false
		}
	}
	if major != wantMajor {
		return major > wantMajor
	}
	if minor != wantMinor {
		return minor > wantMinor
	}
	return patch >= wantPatch
}

func orchestratorRoleDefaultEffort(effs []string) string {
	if slices.Contains(effs, orchestratorDefaultEffort) {
		return orchestratorDefaultEffort
	}
	if len(effs) > 0 {
		return effs[len(effs)-1]
	}
	return ""
}

func orchestratorPresetLabel(displayName, slug string) string {
	if i := strings.Index(displayName, "("); i >= 0 {
		if j := strings.LastIndex(displayName, ")"); j > i+1 {
			if label := strings.TrimSpace(displayName[i+1 : j]); label != "" {
				return label
			}
		}
	}
	if suffix, ok := strings.CutPrefix(slug, orchestratorSlugPrefix+"-"); ok && suffix != "" {
		return strings.ToUpper(suffix[:1]) + suffix[1:]
	}
	return "Carbon"
}

func formatEffortDisplay(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "low":
		return "Low"
	case "medium":
		return "Medium"
	case "high":
		return "High"
	case "xhigh":
		return "XHigh"
	case "max":
		return "Max"
	case "":
		return ""
	default:
		s := strings.TrimSpace(effort)
		return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
	}
}

func formatRoleDisplay(displayName, effort string) string {
	if displayName == "" {
		return ""
	}
	if eff := formatEffortDisplay(effort); eff != "" {
		return fmt.Sprintf("%s (%s)", displayName, eff)
	}
	return displayName
}

// parseRoleDisplay parses an agy settings string such as "Claude Opus 5.5 (High)"
// or "Gemini 4 Neon (XHigh)" into a display name (or slug) and lowercase effort.
func parseRoleDisplay(raw string) (name, effort string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if i := strings.LastIndex(trimmed, "("); i > 0 && strings.HasSuffix(trimmed, ")") {
		candEff := strings.ToLower(strings.TrimSpace(trimmed[i+1 : len(trimmed)-1]))
		if slices.Contains(efforts, candEff) {
			return strings.TrimSpace(trimmed[:i]), candEff
		}
	}
	if modelIDRE.MatchString(trimmed) {
		return splitModelEffort(trimmed)
	}
	return trimmed, ""
}

func fallbackRoleSlug(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	for slug, aliases := range knownRoleDisplayAliases {
		for _, alias := range aliases {
			if strings.EqualFold(alias, trimmed) {
				return slug
			}
		}
	}
	return ""
}

func roleDisplayName(models []*pb.ModelInfo, slug string) string {
	if slug == "" {
		return ""
	}
	for _, m := range models {
		if m.Slug == slug && m.DisplayName != "" {
			return m.DisplayName
		}
		if m.Orchestrator != nil {
			for _, r := range m.Orchestrator.Planners {
				if r.Slug == slug && r.DisplayName != "" {
					return r.DisplayName
				}
			}
			for _, r := range m.Orchestrator.Executors {
				if r.Slug == slug && r.DisplayName != "" {
					return r.DisplayName
				}
			}
		}
	}
	if aliases := knownRoleDisplayAliases[slug]; len(aliases) > 0 {
		return aliases[0]
	}
	return formatDefaultName(slug)
}

func (a *Adapter) resolveRoleSlug(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	if modelIDRE.MatchString(trimmed) {
		base, _ := splitModelEffort(trimmed)
		return base
	}
	a.models.mu.Lock()
	cached := a.models.cached
	a.models.mu.Unlock()
	if cached != nil {
		for _, m := range cached.Models {
			if m.DisplayName != "" && strings.EqualFold(m.DisplayName, trimmed) {
				return m.Slug
			}
			if m.Orchestrator != nil {
				for _, r := range m.Orchestrator.Planners {
					if r.DisplayName != "" && strings.EqualFold(r.DisplayName, trimmed) {
						return r.Slug
					}
				}
				for _, r := range m.Orchestrator.Executors {
					if r.DisplayName != "" && strings.EqualFold(r.DisplayName, trimmed) {
						return r.Slug
					}
				}
			}
		}
	}
	return fallbackRoleSlug(trimmed)
}

func matchRoleModel(raw string, roles []*pb.OrchestratorRoleModel) (slug, effort string, ok bool) {
	name, eff := parseRoleDisplay(raw)
	if name == "" {
		return "", "", false
	}
	var matched *pb.OrchestratorRoleModel
	for _, r := range roles {
		if r.Slug == name || strings.EqualFold(r.DisplayName, name) {
			matched = r
			break
		}
	}
	if matched == nil {
		if fbSlug := fallbackRoleSlug(name); fbSlug != "" {
			for _, r := range roles {
				if r.Slug == fbSlug {
					matched = r
					break
				}
			}
		}
	}
	if matched == nil {
		return "", "", false
	}
	if eff == "" {
		eff = matched.DefaultEffort
	} else if len(matched.Efforts) > 0 && !slices.Contains(matched.Efforts, eff) {
		eff = matched.DefaultEffort
	}
	return matched.Slug, eff, true
}

// CollapseOrchestratorModels groups raw `gemini-pro-orchestrator*` rows from
// `agy models` into a single canonical Orchestrator ModelInfo carrying its
// detected tier metadata (DUAL_ROLE, LEGACY_PRESETS, or FIXED).
// It also returns a lowercased display-name -> slug alias map for statusLine
// and legacy CLI resolution.
func CollapseOrchestratorModels(raw []*pb.ModelInfo, version string) (models []*pb.ModelInfo, aliases map[string]string) {
	aliases = map[string]string{}
	var orchEntries []*pb.ModelInfo
	bySlug := make(map[string]*pb.ModelInfo, len(raw))
	firstOrchIdx := -1

	for i, m := range raw {
		if isOrchestratorSlug(m.Slug) {
			if firstOrchIdx < 0 {
				firstOrchIdx = i
			}
			orchEntries = append(orchEntries, m)
			if m.DisplayName != "" {
				aliases[strings.ToLower(strings.TrimSpace(m.DisplayName))] = m.Slug
			}
		} else {
			bySlug[m.Slug] = m
		}
	}

	if len(orchEntries) == 0 {
		return raw, aliases
	}

	// Pick canonical slug: prefer gemini-pro-orchestrator-neon when present.
	canonicalSlug := orchEntries[0].Slug
	hasNeonOrch := false
	for _, e := range orchEntries {
		if e.Slug == orchestratorNeonSlug {
			canonicalSlug = e.Slug
			hasNeonOrch = true
			break
		}
	}
	aliases[strings.ToLower(orchestratorDisplayName)] = canonicalSlug

	buildRoleList := func(order []string) []*pb.OrchestratorRoleModel {
		out := make([]*pb.OrchestratorRoleModel, 0, len(order))
		for _, slug := range order {
			m, ok := bySlug[slug]
			if !ok {
				continue
			}
			out = append(out, &pb.OrchestratorRoleModel{
				Slug:          m.Slug,
				DisplayName:   m.DisplayName,
				Efforts:       slices.Clone(m.Efforts),
				DefaultEffort: orchestratorRoleDefaultEffort(m.Efforts),
			})
		}
		return out
	}

	planners := buildRoleList(orchestratorPlannerOrder)
	executors := buildRoleList(orchestratorExecutorOrder)

	var orchInfo *pb.OrchestratorInfo
	switch {
	case versionAtLeast(version, 1, 5, 14) && (len(orchEntries) > 1 || hasNeonOrch) && len(planners) > 0 && len(executors) > 0:
		orchInfo = &pb.OrchestratorInfo{
			Mode:                  pb.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE,
			LaunchSlug:            canonicalSlug,
			Planners:              planners,
			Executors:             executors,
			DefaultPlannerModel:   planners[0].Slug,
			DefaultPlannerEffort:  planners[0].DefaultEffort,
			DefaultExecutorModel:  executors[0].Slug,
			DefaultExecutorEffort: executors[0].DefaultEffort,
		}
	case len(orchEntries) > 1:
		presets := make([]*pb.OrchestratorPreset, 0, len(orchEntries))
		for _, e := range orchEntries {
			presets = append(presets, &pb.OrchestratorPreset{
				Slug:        e.Slug,
				DisplayName: e.DisplayName,
				ShortName:   orchestratorPresetLabel(e.DisplayName, e.Slug),
			})
		}
		orchInfo = &pb.OrchestratorInfo{
			Mode:              pb.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS,
			LaunchSlug:        canonicalSlug,
			Presets:           presets,
			DefaultPresetSlug: canonicalSlug,
		}
	default:
		orchInfo = &pb.OrchestratorInfo{
			Mode:                  pb.OrchestratorMode_ORCHESTRATOR_MODE_FIXED,
			LaunchSlug:            canonicalSlug,
			DefaultPlannerModel:   "gemini-4-carbon",
			DefaultPlannerEffort:  orchestratorDefaultEffort,
			DefaultExecutorModel:  "gemini-4-hydrogen",
			DefaultExecutorEffort: orchestratorDefaultEffort,
			FixedPlannerLabel:     formatRoleDisplay(roleDisplayName(raw, "gemini-4-carbon"), orchestratorDefaultEffort),
			FixedExecutorLabel:    formatRoleDisplay(roleDisplayName(raw, "gemini-4-hydrogen"), orchestratorDefaultEffort),
		}
	}

	unified := &pb.ModelInfo{
		Slug:         canonicalSlug,
		DisplayName:  orchestratorDisplayName,
		Orchestrator: orchInfo,
	}

	out := make([]*pb.ModelInfo, 0, len(raw)-len(orchEntries)+1)
	inserted := false
	for i, m := range raw {
		if isOrchestratorSlug(m.Slug) {
			if !inserted && i == firstOrchIdx {
				out = append(out, unified)
				inserted = true
			}
			continue
		}
		out = append(out, m)
	}
	if !inserted {
		out = append(out, unified)
	}
	return out, aliases
}

func applyUserOrchestratorDefaults(info *pb.OrchestratorInfo, raw *orchestratorSetting) {
	if info == nil || info.Mode != pb.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE || raw == nil {
		return
	}
	if slug, eff, ok := matchRoleModel(raw.Planner, info.Planners); ok {
		info.DefaultPlannerModel = slug
		info.DefaultPlannerEffort = eff
	}
	if slug, eff, ok := matchRoleModel(raw.Executor, info.Executors); ok {
		info.DefaultExecutorModel = slug
		info.DefaultExecutorEffort = eff
	}
}

func orchestratorDefaultSelection(info *pb.OrchestratorInfo) *pb.OrchestratorSelection {
	if info == nil {
		return nil
	}
	sel := &pb.OrchestratorSelection{
		PlannerModel:   info.DefaultPlannerModel,
		PlannerEffort:  info.DefaultPlannerEffort,
		ExecutorModel:  info.DefaultExecutorModel,
		ExecutorEffort: info.DefaultExecutorEffort,
	}
	return nonEmptyOrchestratorSelection(sel)
}

func (a *Adapter) readUserOrchestrator() *orchestratorSetting {
	if a.home == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(a.home, "settings.json"))
	if err != nil {
		return nil
	}
	var st struct {
		Orchestrator *orchestratorSetting `json:"orchestrator"`
	}
	if json.Unmarshal(b, &st) != nil || st.Orchestrator == nil {
		return nil
	}
	if strings.TrimSpace(st.Orchestrator.Planner) == "" && strings.TrimSpace(st.Orchestrator.Executor) == "" {
		return nil
	}
	return st.Orchestrator
}

func (a *Adapter) formatOrchestratorSetting(sel *pb.OrchestratorSelection) *orchestratorSetting {
	sel = nonEmptyOrchestratorSelection(sel)
	if sel == nil {
		return nil
	}
	a.models.mu.Lock()
	var cachedModels []*pb.ModelInfo
	if a.models.cached != nil {
		cachedModels = a.models.cached.Models
	}
	a.models.mu.Unlock()
	out := &orchestratorSetting{}
	if sel.PlannerModel != "" {
		out.Planner = formatRoleDisplay(roleDisplayName(cachedModels, sel.PlannerModel), sel.PlannerEffort)
	}
	if sel.ExecutorModel != "" {
		out.Executor = formatRoleDisplay(roleDisplayName(cachedModels, sel.ExecutorModel), sel.ExecutorEffort)
	}
	if out.Planner == "" && out.Executor == "" {
		return nil
	}
	return out
}

// alignedOrchestratorSlug returns the orchestrator preset slug matching
// plannerSlug when the account exposes that preset (e.g. gemini-4-carbon ->
// gemini-pro-orchestrator so agy's startup banner and statusLine display
// "Orchestrator (Carbon)" instead of "Orchestrator (Neon)"). Returns "" when
// no rewrite is needed or safe.
func (a *Adapter) alignedOrchestratorSlug(curModel, plannerSlug string) string {
	if !isOrchestratorSlug(curModel) {
		return ""
	}
	want, ok := orchestratorPresetByPlanner[strings.TrimSpace(plannerSlug)]
	if !ok || want == curModel {
		return ""
	}
	a.models.mu.Lock()
	cached := a.models.cached
	aliases := a.models.rawAliases
	a.models.mu.Unlock()
	if cached != nil {
		available := false
		for _, slug := range aliases {
			if slug == want {
				available = true
				break
			}
		}
		if !available {
			for _, m := range cached.Models {
				if m.Slug == want {
					available = true
					break
				}
				if m.Orchestrator != nil {
					for _, p := range m.Orchestrator.Presets {
						if p.Slug == want {
							available = true
							break
						}
					}
				}
			}
		}
		if !available {
			return ""
		}
	}
	return want
}

// orchestratorLaunchSlug aligns the --model orchestrator preset slug with the
// selected Planner when the account exposes that preset. Returns "" when no
// rewrite is needed or safe.
func (a *Adapter) orchestratorLaunchSlug(args []string, sel *pb.OrchestratorSelection, orch *orchestratorSetting) string {
	curModel := flagValue(args, "--model")
	if !isOrchestratorSlug(curModel) {
		return ""
	}
	plannerSlug := ""
	if sel != nil {
		plannerSlug = strings.TrimSpace(sel.PlannerModel)
	}
	if plannerSlug == "" && orch != nil && orch.Planner != "" {
		name, _ := parseRoleDisplay(orch.Planner)
		plannerSlug = a.resolveRoleSlug(name)
	}
	return a.alignedOrchestratorSlug(curModel, plannerSlug)
}

func (a *Adapter) canFetchModels() bool {
	bin := a.Bin()
	return bin != "" && bin != "agy" && bin != "/usr/bin/true" && bin != "/bin/true"
}

func (a *Adapter) cachedOrFetchedModels() *pb.ListModelsResponse {
	if cached, aliases := a.models.snapshot(a.Bin()); cached != nil {
		return modelResponse(cached, a.readDefaultModel(), a.readUserOrchestrator(), aliases)
	}
	if !a.canFetchModels() {
		return nil
	}
	resp, err := a.Models(context.Background())
	if err != nil {
		return nil
	}
	return resp
}

// IsOrchestratorModel implements agent.OrchestratorSupport.
func (a *Adapter) IsOrchestratorModel(raw string) bool {
	return isOrchestratorRawName(raw)
}

// ValidateOrchestratorSelection implements agent.OrchestratorSupport.
func (a *Adapter) ValidateOrchestratorSelection(sel *pb.OrchestratorSelection) error {
	sel = nonEmptyOrchestratorSelection(sel)
	if sel == nil {
		return nil
	}
	if sel.PlannerModel != "" && !agent.SafeValue.MatchString(sel.PlannerModel) {
		return fmt.Errorf("invalid orchestrator planner model %q", sel.PlannerModel)
	}
	if sel.ExecutorModel != "" && !agent.SafeValue.MatchString(sel.ExecutorModel) {
		return fmt.Errorf("invalid orchestrator executor model %q", sel.ExecutorModel)
	}
	if err := CheckEffort(sel.PlannerEffort); err != nil {
		return fmt.Errorf("orchestrator planner: %w", err)
	}
	if err := CheckEffort(sel.ExecutorEffort); err != nil {
		return fmt.Errorf("orchestrator executor: %w", err)
	}
	if resp := a.cachedOrFetchedModels(); resp != nil {
		orch := findOrchestratorInfo(resp.Models)
		if orch != nil && orch.Mode == pb.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE {
			if err := validateRoleChoice("planner", sel.PlannerModel, sel.PlannerEffort, orch.Planners); err != nil {
				return err
			}
			if err := validateRoleChoice("executor", sel.ExecutorModel, sel.ExecutorEffort, orch.Executors); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateRoleChoice(roleName, model, effort string, allowed []*pb.OrchestratorRoleModel) error {
	if model == "" {
		return nil
	}
	for _, r := range allowed {
		if r.Slug == model {
			if effort != "" && len(r.Efforts) > 0 && !slices.Contains(r.Efforts, effort) {
				return fmt.Errorf("orchestrator %s effort %q is not supported by %s", roleName, effort, model)
			}
			return nil
		}
	}
	return fmt.Errorf("orchestrator %s model %q is not available", roleName, model)
}

func findOrchestratorInfo(models []*pb.ModelInfo) *pb.OrchestratorInfo {
	for _, m := range models {
		if m.Orchestrator != nil {
			return m.Orchestrator
		}
	}
	return nil
}

func findOrchestratorModel(models []*pb.ModelInfo) *pb.ModelInfo {
	for _, m := range models {
		if m.Orchestrator != nil {
			return m
		}
	}
	return nil
}

func fillRoleFromDefaults(model, effort string, fallbackModel, fallbackEffort string, allowed []*pb.OrchestratorRoleModel) (string, string) {
	if model == "" {
		model = fallbackModel
		if effort == "" {
			effort = fallbackEffort
		}
	}
	if model == "" && len(allowed) > 0 {
		model = allowed[0].Slug
	}
	if effort == "" {
		for _, r := range allowed {
			if r.Slug == model {
				effort = r.DefaultEffort
				break
			}
		}
	}
	if effort == "" && model == fallbackModel {
		effort = fallbackEffort
	}
	if effort == "" {
		effort = orchestratorDefaultEffort
	}
	return model, effort
}

// NormalizeOrchestrator implements agent.OrchestratorSupport.
func (a *Adapter) NormalizeOrchestrator(model string, req, machineDefault *pb.OrchestratorSelection) (string, *pb.OrchestratorSelection, *pb.OrchestratorSelection, error) {
	req = nonEmptyOrchestratorSelection(req)
	machineDefault = nonEmptyOrchestratorSelection(machineDefault)

	effectiveModel := strings.TrimSpace(model)
	isOrch := isOrchestratorRawName(effectiveModel)
	if effectiveModel == "" {
		isOrch = isOrchestratorRawName(a.readDefaultModel())
	}

	if !isOrch {
		if req != nil {
			return model, nil, nil, errors.New("orchestrator planner/executor selection requires the Orchestrator model")
		}
		return model, nil, nil, nil
	}

	resp := a.cachedOrFetchedModels()
	var orchModel *pb.ModelInfo
	if resp != nil {
		orchModel = findOrchestratorModel(resp.Models)
	}

	// Normalize display names ("Orchestrator", "Orchestrator (Carbon)") into a
	// real CLI slug without overriding explicit legacy preset slugs.
	resolvedModel := effectiveModel
	if resolvedModel != "" && !isOrchestratorSlug(resolvedModel) {
		if slug := a.models.Resolve(a.Bin(), resolvedModel); slug != "" {
			resolvedModel = slug
		} else if orchModel != nil {
			resolvedModel = orchModel.Slug
		}
	}

	if orchModel != nil && orchModel.Orchestrator != nil {
		info := orchModel.Orchestrator
		switch info.Mode {
		case pb.OrchestratorMode_ORCHESTRATOR_MODE_FIXED:
			if req != nil {
				return resolvedModel, nil, nil, errors.New("this Antigravity account uses a fixed Orchestrator configuration")
			}
			return resolvedModel, nil, orchestratorDefaultSelection(info), nil

		case pb.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS:
			if req != nil {
				return resolvedModel, nil, nil, errors.New("this Antigravity CLI version does not support separate Planner and Executor models")
			}
			return resolvedModel, nil, nil, nil

		case pb.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE:
			base := orchestratorDefaultSelection(info)
			if base == nil {
				base = &pb.OrchestratorSelection{}
			}
			// Explicit request overrides machine default; machine default overrides CLI default.
			chosen := req
			if chosen == nil {
				chosen = machineDefault
			}
			if chosen == nil {
				// Let agy inherit user's own settings.json; record display pair on session meta.
				displaySel := orchestratorDefaultSelection(info)
				if resolvedModel != "" && resolvedModel == orchModel.Slug && displaySel != nil && a.readUserOrchestrator() != nil {
					if aligned := a.alignedOrchestratorSlug(resolvedModel, displaySel.PlannerModel); aligned != "" {
						resolvedModel = aligned
					}
				}
				return resolvedModel, nil, displaySel, nil
			}
			if err := a.ValidateOrchestratorSelection(chosen); err != nil {
				return resolvedModel, nil, nil, err
			}
			fbPlannerModel, fbPlannerEffort := base.PlannerModel, base.PlannerEffort
			fbExecModel, fbExecEffort := base.ExecutorModel, base.ExecutorEffort
			if req != nil && machineDefault != nil {
				if machineDefault.PlannerModel != "" {
					fbPlannerModel = machineDefault.PlannerModel
					if machineDefault.PlannerEffort != "" {
						fbPlannerEffort = machineDefault.PlannerEffort
					}
				}
				if machineDefault.ExecutorModel != "" {
					fbExecModel = machineDefault.ExecutorModel
					if machineDefault.ExecutorEffort != "" {
						fbExecEffort = machineDefault.ExecutorEffort
					}
				}
			}
			pm, pe := fillRoleFromDefaults(chosen.PlannerModel, chosen.PlannerEffort, fbPlannerModel, fbPlannerEffort, info.Planners)
			em, ee := fillRoleFromDefaults(chosen.ExecutorModel, chosen.ExecutorEffort, fbExecModel, fbExecEffort, info.Executors)
			if err := validateRoleChoice("planner", pm, pe, info.Planners); err != nil {
				return resolvedModel, nil, nil, err
			}
			if err := validateRoleChoice("executor", em, ee, info.Executors); err != nil {
				return resolvedModel, nil, nil, err
			}
			resolved := &pb.OrchestratorSelection{
				PlannerModel:   pm,
				PlannerEffort:  pe,
				ExecutorModel:  em,
				ExecutorEffort: ee,
			}
			if (resolvedModel == "" || req != nil) && orchModel.Slug != "" {
				resolvedModel = orchModel.Slug
			}
			if aligned := a.alignedOrchestratorSlug(resolvedModel, resolved.PlannerModel); aligned != "" {
				resolvedModel = aligned
			}
			return resolvedModel, resolved, proto.CloneOf(resolved), nil
		}
	}

	// Catalog unavailable (e.g. cold adapter or unit test stub): still validate format.
	chosen := req
	if chosen == nil {
		chosen = machineDefault
	}
	if chosen == nil {
		return resolvedModel, nil, nil, nil
	}
	if err := a.ValidateOrchestratorSelection(chosen); err != nil {
		return resolvedModel, nil, nil, err
	}
	pm, pe := fillRoleFromDefaults(chosen.PlannerModel, chosen.PlannerEffort, "gemini-4-neon", orchestratorDefaultEffort, nil)
	em, ee := fillRoleFromDefaults(chosen.ExecutorModel, chosen.ExecutorEffort, "gemini-4-hydrogen", orchestratorDefaultEffort, nil)
	resolved := &pb.OrchestratorSelection{
		PlannerModel:   pm,
		PlannerEffort:  pe,
		ExecutorModel:  em,
		ExecutorEffort: ee,
	}
	if aligned := a.alignedOrchestratorSlug(resolvedModel, resolved.PlannerModel); aligned != "" {
		resolvedModel = aligned
	}
	return resolvedModel, resolved, proto.CloneOf(resolved), nil
}
