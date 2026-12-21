package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/contextio"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
	"github.com/Lewin671/remote-agent/internal/i18n"
)

// --- models ---

// listModels lists the models a CLI's sessions can switch to.
func (d *Daemon) listModels(k pb.Agent) (*pb.ListModelsResponse, error) {
	return d.listModelsContext(context.Background(), k)
}

func (d *Daemon) listModelsContext(ctx context.Context, k pb.Agent) (*pb.ListModelsResponse, error) {
	ag, err := d.knownAgent(k)
	if err != nil {
		return nil, err
	}
	return ag.Models(ctx)
}

// --- directories ---

const maxDirectoryEntries = 20000
const directoryBatchSize = 256

type directoryReader interface {
	ReadDir(int) ([]os.DirEntry, error)
	Close() error
}

// listDirectories lists the folders in a directory, hidden ones left out.
func listDirectories(ctx context.Context, path string, openDir func(string) (directoryReader, error)) (*pb.ListDirectoriesResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, contextio.Timeout)
	defer cancel()
	home, _ := os.UserHomeDir()
	switch {
	case path == "" || path == "~":
		path = home
	case strings.HasPrefix(path, "~/"):
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("path must be absolute")
	}
	path = filepath.Clean(path)
	if openDir == nil {
		openDir = func(path string) (directoryReader, error) { return os.Open(path) }
	}
	return contextio.Read(ctx, func() (*pb.ListDirectoriesResponse, error) {
		dir, err := openDir(path)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", path, err)
		}
		defer dir.Close()
		out := &pb.ListDirectoriesResponse{Path: path, Home: home}
		if parent := filepath.Dir(path); parent != path {
			out.Parent = parent
		}
		scanned := 0
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			entries, readErr := dir.ReadDir(directoryBatchSize)
			if readErr != nil && readErr != io.EOF {
				return nil, fmt.Errorf("list %s: %w", path, readErr)
			}
			for _, e := range entries {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				scanned++
				if scanned > maxDirectoryEntries {
					return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("directory exceeds the 20000-entry scan limit"))
				}
				if strings.HasPrefix(e.Name(), ".") {
					continue
				}
				isDir := e.IsDir()
				if e.Type()&os.ModeSymlink != 0 {
					st, err := os.Stat(filepath.Join(path, e.Name()))
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					isDir = err == nil && st.IsDir()
				}
				if isDir {
					out.Dirs = append(out.Dirs, e.Name())
				}
			}
			if readErr == io.EOF {
				break
			}
		}
		sort.Slice(out.Dirs, func(i, j int) bool { return strings.ToLower(out.Dirs[i]) < strings.ToLower(out.Dirs[j]) })
		if len(out.Dirs) > 1000 {
			out.Dirs = out.Dirs[:1000]
		}
		return out, nil
	})
}

func writeFileAtomic(path string, b []byte) error {
	return writeFileSync(path, b)
}

// --- new sessions ---

// sessionArgs turns a create request's choices, or the daemon's defaults
// for the CLI, into its arguments.
// defaultMode is the approval mode a session of ag started in cwd without
// one gets: the daemon's default for the CLI, else the CLI's own.
func (d *Daemon) defaultMode(ag agent.Adapter, cwd string) (pb.ApprovalMode, pb.DefaultModeSource, bool) {
	st := d.settings()
	def := defaultsFor(st, ag.Kind()).Mode
	if def != pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
		return def, pb.DefaultModeSource_DEFAULT_MODE_SOURCE_DAEMON_SETTINGS, false
	}
	type observation struct {
		mode          pb.ApprovalMode
		known, varies bool
	}
	got, err := contextio.Read(context.Background(), func() (observation, error) { m, k, v := ag.DefaultMode(cwd); return observation{m, k, v}, nil })
	if err != nil {
		return pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED, pb.DefaultModeSource_DEFAULT_MODE_SOURCE_UNSPECIFIED, true
	}
	m, known, varies := got.mode, got.known, got.varies
	if !known {
		return pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED, pb.DefaultModeSource_DEFAULT_MODE_SOURCE_UNSPECIFIED, varies
	}
	return m, pb.DefaultModeSource_DEFAULT_MODE_SOURCE_CLI_CONFIG, varies
}

const daemonCliLocale = "en"

func findCatalogModel(models []*pb.ModelInfo, raw string) (*pb.ModelInfo, string) {
	for _, m := range models {
		if m.Slug == raw {
			return m, m.Slug
		}
		if m.Orchestrator != nil {
			for _, p := range m.Orchestrator.Presets {
				if p.Slug == raw {
					return m, p.Slug
				}
			}
		}
	}
	trimmed := strings.TrimSpace(raw)
	var byName *pb.ModelInfo
	for _, m := range models {
		if m.DisplayName != "" && strings.EqualFold(trimmed, m.DisplayName) {
			if byName != nil && byName.Slug != m.Slug {
				return nil, ""
			}
			byName = m
		}
		if m.Orchestrator != nil {
			for _, p := range m.Orchestrator.Presets {
				if (p.DisplayName != "" && strings.EqualFold(trimmed, p.DisplayName)) ||
					(p.ShortName != "" && strings.EqualFold(trimmed, fmt.Sprintf("Orchestrator (%s)", p.ShortName))) {
					return m, p.Slug
				}
			}
		}
	}
	if byName != nil {
		return byName, byName.Slug
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(trimmed, "gemini-pro-orchestrator") || strings.HasPrefix(lower, "orchestrator (") {
		for _, m := range models {
			if m.Orchestrator != nil {
				if strings.HasPrefix(trimmed, "gemini-pro-orchestrator") {
					return m, trimmed
				}
				return m, m.Slug
			}
		}
	}
	return nil, ""
}

// resolveModelAndEffort normalizes a model slug or client display name against
// the CLI's catalog when available and validates per-model effort support.
func resolveModelAndEffort(ctx context.Context, ag agent.Adapter, model, effort string, inheritedEffort bool) (string, string, *pb.ModelInfo, error) {
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	if model == "" {
		return "", effort, nil, nil
	}
	var matched *pb.ModelInfo
	matchedSlug := ""
	if ag.ShouldLoadModels(model, effort) {
		if resp, err := ag.Models(ctx); err == nil && resp != nil && len(resp.Models) > 0 {
			matched, matchedSlug = findCatalogModel(resp.Models, model)
			if matched == nil {
				base, inline := ag.SplitModelEffort(model)
				if inline != "" {
					if m, slug := findCatalogModel(resp.Models, base); m != nil && slices.Contains(m.Efforts, inline) {
						if effort != "" && effort != inline {
							return "", "", nil, errors.New(i18n.NewSessionCliEffortUnsupportedForModel(daemonCliLocale, effort, model, inline))
						}
						matched, matchedSlug = m, slug
						effort = inline
					}
				}
			}
		}
	}
	if matched != nil {
		model = matchedSlug
		if model == "" {
			model = matched.Slug
		}
		if effort != "" {
			if len(matched.Efforts) == 0 && ag.Capabilities().EffortlessModels {
				if inheritedEffort {
					effort = ""
				} else {
					return "", "", matched, &agent.EffortNotSupportedError{Msg: i18n.NewSessionCliModelNoEffort(daemonCliLocale, model)}
				}
			} else if len(matched.Efforts) > 0 && !slices.Contains(matched.Efforts, effort) {
				if inheritedEffort {
					effort = ""
				} else {
					return "", "", matched, errors.New(i18n.NewSessionCliEffortUnsupportedForModel(daemonCliLocale, effort, model, strings.Join(matched.Efforts, ", ")))
				}
			}
		}
		return model, effort, matched, nil
	}
	if !agent.SafeModelValue.MatchString(model) {
		return "", "", nil, errors.New(i18n.NewSessionCliModelInvalid(daemonCliLocale, ag.ID(), model))
	}
	return model, effort, nil, nil
}

type sessionLaunchSpec struct {
	args        []string
	launchOrch  *pb.OrchestratorSelection
	displayOrch *pb.OrchestratorSelection
}

func (d *Daemon) sessionArgs(ag agent.Adapter, req *pb.CreateSessionRequest) ([]string, error) {
	return d.sessionArgsContext(context.Background(), ag, req)
}

func (d *Daemon) sessionArgsContext(ctx context.Context, ag agent.Adapter, req *pb.CreateSessionRequest) ([]string, error) {
	spec, err := d.sessionLaunchSpecContext(ctx, ag, req)
	if err != nil {
		return nil, err
	}
	return spec.args, nil
}

func (d *Daemon) sessionLaunchSpecContext(ctx context.Context, ag agent.Adapter, req *pb.CreateSessionRequest) (sessionLaunchSpec, error) {
	st, err := d.settingsStore.GetContext(ctx)
	if err != nil {
		return sessionLaunchSpec{}, err
	}
	model, effort, mode := req.Model, req.Effort, req.Mode
	def := defaultsFor(st, ag.Kind())
	inheritedEffort := false
	var orchDef *pb.OrchestratorSelection
	if model == "" {
		model = def.Model
		if effort == "" && def.Effort != "" {
			effort, inheritedEffort = def.Effort, true
		}
		orchDef = def.Orchestrator
	} else {
		if effort == "" && model == def.Model && def.Effort != "" {
			effort, inheritedEffort = def.Effort, true
		}
		if osup, ok := ag.(agent.OrchestratorSupport); ok && def.Model != "" && osup.IsOrchestratorModel(model) && osup.IsOrchestratorModel(def.Model) {
			orchDef = def.Orchestrator
		}
	}
	if mode == pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
		mode = def.Mode
	}
	orchReq := req.Orchestrator
	if isEmptyOrchestratorSelection(orchReq) {
		orchReq = nil
	}
	if isEmptyOrchestratorSelection(orchDef) {
		orchDef = nil
	}
	resolvedModel, resolvedEffort, _, err := resolveModelAndEffort(ctx, ag, model, effort, inheritedEffort)
	if err != nil {
		return sessionLaunchSpec{}, err
	}
	if err := ctx.Err(); err != nil {
		return sessionLaunchSpec{}, err
	}
	return contextio.Read(ctx, func() (sessionLaunchSpec, error) {
		var launchOrch, displayOrch *pb.OrchestratorSelection
		if osup, ok := ag.(agent.OrchestratorSupport); ok {
			resolvedModel, launchOrch, displayOrch, err = osup.NormalizeOrchestrator(resolvedModel, orchReq, orchDef)
			if err != nil {
				return sessionLaunchSpec{}, err
			}
		} else if orchReq != nil {
			return sessionLaunchSpec{}, settings.ErrOrchestratorUnsupported(ag.Name())
		}
		args, err := ag.Options(req.Args, resolvedModel, resolvedEffort, mode)
		var noEffort *agent.EffortNotSupportedError
		if inheritedEffort && errors.As(err, &noEffort) {
			args, err = ag.Options(req.Args, resolvedModel, "", mode)
		}
		if err != nil {
			return sessionLaunchSpec{}, err
		}
		return sessionLaunchSpec{args: args, launchOrch: launchOrch, displayOrch: displayOrch}, nil
	})
}
