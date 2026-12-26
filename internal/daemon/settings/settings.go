package settings

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/contextio"
	"github.com/Lewin671/remote-agent/internal/fsutil"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	DefaultImageUploadQuotaBytes = int64(1 << 30)
	MinImageUploadQuotaBytes     = int64(32 << 20)
	MaxImageUploadQuotaBytes     = int64(1024 << 30)

	DefaultIdleCloseMinutes = 6 * 60
	MinIdleCloseMinutes     = 60
	MaxIdleCloseMinutes     = 7 * 24 * 60

	MinApprovalTimeout = 30 * time.Second
)

// MaxApprovalTimeout keeps the timeout below the hook's own, after which
// the CLI would ask in the terminal instead (architecture §7).
var MaxApprovalTimeout = time.Duration(agent.HookTimeoutSeconds-60) * time.Second

type agentDisabledError struct{ error }

func (e agentDisabledError) Unwrap() error       { return e.error }
func (e agentDisabledError) AgentDisabled() bool { return true }

var (
	ErrCannotDisableLastAgent       = errors.New("cannot_disable_last_agent: at least one installed CLI must remain enabled")
	ErrAgentDisabled          error = agentDisabledError{errors.New("agent_disabled: this CLI is disabled on this machine")}
)

// InvalidArgumentError marks settings validation failures so the RPC layer can
// map them to InvalidArgument without coupling settings to connectrpc.
type InvalidArgumentError struct{ Err error }

func (e *InvalidArgumentError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *InvalidArgumentError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ErrOrchestratorUnsupported formats the shared orchestrator-unsupported validation error.
func ErrOrchestratorUnsupported(agentName string) error {
	return fmt.Errorf("%s does not support orchestrator settings", agentName)
}

// Host supplies daemon paths, default timeout, and agent metadata to Store.
// Store never holds mu when calling Host methods, and resolves paths/adapters
// before acquiring commitMu.
type Host interface {
	StateFile() string
	DefaultApprovalTimeout() time.Duration
	Adapters() []agent.Adapter
	ResolveKind(pb.Agent) pb.Agent
	DefaultsFor(*pb.DaemonSettings, pb.Agent) *pb.AgentDefaults
}

// Store owns settings.json persistence and its synchronized in-memory cache.
type Store struct {
	host Host

	commitMu sync.Mutex // serializes settings file + cache commits, never the security gate
	mu       sync.Mutex
	cached   *pb.DaemonSettings
}

func New(host Host) *Store {
	return &Store{host: host}
}

func (s *Store) Path() string { return s.host.StateFile() }

// Get returns the daemon settings, defaults filled in.
func (s *Store) Get() *pb.DaemonSettings {
	st, _ := s.GetContext(context.Background())
	if st == nil {
		st = &pb.DaemonSettings{
			ApprovalTimeoutSeconds: int32(s.host.DefaultApprovalTimeout() / time.Second),
			ImageUploadQuotaBytes:  DefaultImageUploadQuotaBytes,
			IdleCloseMinutes:       DefaultIdleCloseMinutes,
		}
	}
	return st
}

func (s *Store) GetContext(ctx context.Context) (*pb.DaemonSettings, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.getWith(ctx, s.host.StateFile(), s.host.DefaultApprovalTimeout())
}

func (s *Store) getWith(ctx context.Context, path string, defTimeout time.Duration) (*pb.DaemonSettings, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	st := proto.CloneOf(s.cached)
	s.mu.Unlock()
	if st == nil {
		b, err := contextio.ReadFile(ctx, path)
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, err
		}
		loaded := &pb.DaemonSettings{}
		if err == nil {
			_ = protojson.Unmarshal(b, loaded)
		}
		s.mu.Lock()
		if s.cached == nil {
			s.cached = loaded
		}
		st = proto.CloneOf(s.cached)
		s.mu.Unlock()
	}
	return fillDefaults(st, defTimeout), nil
}

func fillDefaults(st *pb.DaemonSettings, defTimeout time.Duration) *pb.DaemonSettings {
	if st.ApprovalTimeoutSeconds == 0 {
		st.ApprovalTimeoutSeconds = int32(defTimeout / time.Second)
	}
	if st.ImageUploadQuotaBytes == 0 {
		st.ImageUploadQuotaBytes = DefaultImageUploadQuotaBytes
	}
	if st.IdleCloseMinutes == 0 {
		st.IdleCloseMinutes = DefaultIdleCloseMinutes
	}
	st.DisabledAgents = NormalizeDisabledAgents(st.DisabledAgents)
	return st
}

func NormalizeDisabledAgents(in []pb.Agent) []pb.Agent {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[pb.Agent]bool, len(in))
	var out []pb.Agent
	for _, a := range in {
		if a == pb.Agent_AGENT_UNSPECIFIED {
			continue
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func InstalledKinds(adapters []agent.Adapter) []pb.Agent {
	var out []pb.Agent
	for _, a := range adapters {
		if a != nil && a.Bin() != "" {
			out = append(out, a.Kind())
		}
	}
	return out
}

func (s *Store) IsAgentDisabled(k pb.Agent) bool {
	k = s.host.ResolveKind(k)
	st := s.Get()
	return slices.Contains(st.DisabledAgents, k)
}

func EnabledCount(disabled, installed []pb.Agent) int {
	n := 0
	for _, k := range installed {
		if !slices.Contains(disabled, k) {
			n++
		}
	}
	return n
}

// ReconcileEnabledAgents re-enables one installed CLI if the user uninstalled
// the last remaining enabled CLI locally while other disabled CLIs are still installed.
func (s *Store) ReconcileEnabledAgents() {
	adapters := s.host.Adapters()
	installed := InstalledKinds(adapters)
	if len(installed) == 0 {
		return
	}
	path := s.host.StateFile()
	defTimeout := s.host.DefaultApprovalTimeout()

	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	cur, err := s.getWith(context.Background(), path, defTimeout)
	if err != nil {
		return
	}
	if EnabledCount(cur.DisabledAgents, installed) > 0 {
		return
	}
	st := proto.CloneOf(cur)
	var nextDisabled []pb.Agent
	for _, a := range st.DisabledAgents {
		if a != installed[0] {
			nextDisabled = append(nextDisabled, a)
		}
	}
	st.DisabledAgents = NormalizeDisabledAgents(nextDisabled)
	st.Revision = cur.Revision + 1
	_, _ = s.saveLocked(st, path, defTimeout, fsutil.WriteFileSync)
}

func (s *Store) UpdateSettings(st *pb.DaemonSettings) (*pb.DaemonSettings, error) {
	return s.Update(&pb.UpdateSettingsRequest{Settings: st})
}

func (s *Store) Update(req *pb.UpdateSettingsRequest) (res *pb.DaemonSettings, resultErr error) {
	return s.UpdateContext(context.Background(), req)
}

func (s *Store) validateSettings(st *pb.DaemonSettings, adapters []agent.Adapter) error {
	for _, n := range []int64{st.ImageUploadQuotaBytes} {
		if n != 0 && (n < MinImageUploadQuotaBytes || n > MaxImageUploadQuotaBytes) {
			return errors.New("image storage limits must be between 32 MiB and 1 TiB")
		}
	}
	if n := st.IdleCloseMinutes; n < 0 {
		st.IdleCloseMinutes = -1
	} else if n != 0 && (n < MinIdleCloseMinutes || n > MaxIdleCloseMinutes) {
		return fmt.Errorf("idle close must be off or between %d and %d minutes", MinIdleCloseMinutes, MaxIdleCloseMinutes)
	}
	t := time.Duration(st.ApprovalTimeoutSeconds) * time.Second
	if st.ApprovalTimeoutSeconds != 0 && (t < MinApprovalTimeout || t > MaxApprovalTimeout) {
		return fmt.Errorf("approval timeout must be between 30s and %s", MaxApprovalTimeout)
	}
	for _, a := range adapters {
		def := s.host.DefaultsFor(st, a.Kind())
		if def.Mode == pb.ApprovalMode_APPROVAL_MODE_PLAN {
			return errors.New("new sessions cannot start in Plan mode")
		}
		if def.Effort != "" {
			if err := a.CheckEffort(def.Effort); err != nil {
				return err
			}
		}
		if def.Model != "" && !agent.SafeModelValue.MatchString(def.Model) {
			return fmt.Errorf("invalid model %q", def.Model)
		}
		if def.Orchestrator != nil {
			if IsEmptyOrchestratorSelection(def.Orchestrator) {
				def.Orchestrator = nil
			} else if osup, ok := a.(agent.OrchestratorSupport); ok {
				if err := osup.ValidateOrchestratorSelection(def.Orchestrator); err != nil {
					return err
				}
			} else {
				return ErrOrchestratorUnsupported(a.Name())
			}
		}
	}
	return nil
}

func (s *Store) prewarmOrchestratorModels(ctx context.Context, st *pb.DaemonSettings, adapters []agent.Adapter) {
	if st == nil {
		return
	}
	for _, a := range adapters {
		def := s.host.DefaultsFor(st, a.Kind())
		if def.Orchestrator != nil && !IsEmptyOrchestratorSelection(def.Orchestrator) {
			if _, ok := a.(agent.OrchestratorSupport); ok {
				_, _ = a.Models(ctx)
			}
		}
	}
}

func (s *Store) UpdateContext(ctx context.Context, req *pb.UpdateSettingsRequest) (res *pb.DaemonSettings, resultErr error) {
	saving := false
	defer func() {
		if !saving && resultErr != nil && !errors.Is(resultErr, context.Canceled) && !errors.Is(resultErr, context.DeadlineExceeded) {
			resultErr = outcome.FinalError(resultErr)
		}
	}()
	if req == nil || (req.Settings == nil && req.ToggleAgent == nil) {
		return nil, &InvalidArgumentError{Err: errors.New("settings are required")}
	}
	if req.ToggleAgent != nil && req.ToggleEnabled == nil {
		return nil, &InvalidArgumentError{Err: errors.New("toggle_enabled is required with toggle_agent")}
	}

	adapters := s.host.Adapters()
	installed := InstalledKinds(adapters)
	path := s.host.StateFile()
	defTimeout := s.host.DefaultApprovalTimeout()
	var toggleTarget pb.Agent
	if req.ToggleAgent != nil {
		toggleTarget = s.host.ResolveKind(req.GetToggleAgent())
	}

	if req.ToggleAgent == nil {
		st := proto.CloneOf(req.Settings)
		s.prewarmOrchestratorModels(ctx, st, adapters)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.validateSettings(st, adapters); err != nil {
			return nil, &InvalidArgumentError{Err: err}
		}
		s.commitMu.Lock()
		defer s.commitMu.Unlock()
		cur, err := s.getWith(ctx, path, defTimeout)
		if err != nil {
			return nil, err
		}
		st.DisabledAgents = append([]pb.Agent(nil), cur.DisabledAgents...)
		if len(installed) > 0 && EnabledCount(st.DisabledAgents, installed) == 0 {
			return nil, ErrCannotDisableLastAgent
		}
		st.Revision = cur.Revision + 1
		saving = true
		return s.saveLocked(st, path, defTimeout, fsutil.WriteFileSync)
	}

	if cur, err := s.getWith(ctx, path, defTimeout); err == nil {
		s.prewarmOrchestratorModels(ctx, cur, adapters)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.commitMu.Lock()
	defer s.commitMu.Unlock()

	cur, err := s.getWith(ctx, path, defTimeout)
	if err != nil {
		return nil, err
	}
	st := proto.CloneOf(cur)
	enabled := req.GetToggleEnabled()
	var nextDisabled []pb.Agent
	for _, a := range st.DisabledAgents {
		if a != toggleTarget {
			nextDisabled = append(nextDisabled, a)
		}
	}
	if !enabled {
		nextDisabled = append(nextDisabled, toggleTarget)
	}
	st.DisabledAgents = NormalizeDisabledAgents(nextDisabled)
	if err := s.validateSettings(st, adapters); err != nil {
		return nil, &InvalidArgumentError{Err: err}
	}
	if len(installed) > 0 && EnabledCount(st.DisabledAgents, installed) == 0 {
		return nil, ErrCannotDisableLastAgent
	}
	st.Revision = cur.Revision + 1
	saving = true
	return s.saveLocked(st, path, defTimeout, fsutil.WriteFileSync)
}

// saveWith commits the file and its in-memory projection together.
func (s *Store) saveWith(st *pb.DaemonSettings, write func(string, []byte) error) (*pb.DaemonSettings, error) {
	path := s.host.StateFile()
	defTimeout := s.host.DefaultApprovalTimeout()
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	return s.saveLocked(st, path, defTimeout, write)
}

func (s *Store) saveLocked(st *pb.DaemonSettings, path string, defTimeout time.Duration, write func(string, []byte) error) (*pb.DaemonSettings, error) {
	b, err := protojson.Marshal(st)
	if err != nil {
		return nil, err
	}
	if err := write(path, b); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cached = proto.CloneOf(st)
	out := proto.CloneOf(s.cached)
	s.mu.Unlock()
	return fillDefaults(out, defTimeout), nil
}

// ApprovalTimeout is the configured timeout, else the daemon's flag (preserving
// sub-second test defaults when ApprovalTimeoutSeconds == 0).
func (s *Store) ApprovalTimeout() time.Duration {
	s.Get() // loads the file once
	s.mu.Lock()
	sec := s.cached.GetApprovalTimeoutSeconds()
	s.mu.Unlock()
	if sec > 0 {
		return time.Duration(sec) * time.Second
	}
	return s.host.DefaultApprovalTimeout()
}

// IdleCloseAfter is how long a session must be idle to be closed; zero when
// closing idle sessions is turned off.
func (s *Store) IdleCloseAfter() time.Duration {
	n := s.Get().IdleCloseMinutes
	if n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Minute
}

func IsEmptyOrchestratorSelection(sel *pb.OrchestratorSelection) bool {
	if sel == nil {
		return true
	}
	return strings.TrimSpace(sel.PlannerModel) == "" &&
		strings.TrimSpace(sel.PlannerEffort) == "" &&
		strings.TrimSpace(sel.ExecutorModel) == "" &&
		strings.TrimSpace(sel.ExecutorEffort) == ""
}
