package daemon

import (
	"path/filepath"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
)

var (
	errAgentDisabled             = settings.ErrAgentDisabled
	isEmptyOrchestratorSelection = settings.IsEmptyOrchestratorSelection
)

// settingsHost adapts Daemon to settings.Host.
type settingsHost struct{ d *Daemon }

func (h settingsHost) StateFile() string                     { return filepath.Join(h.d.dir, "settings.json") }
func (h settingsHost) DefaultApprovalTimeout() time.Duration { return h.d.cfg.ApprovalTimeout }
func (h settingsHost) Adapters() []agent.Adapter             { return h.d.adapterList() }
func (h settingsHost) ResolveKind(k pb.Agent) pb.Agent       { return resolveKind(k) }
func (h settingsHost) DefaultsFor(st *pb.DaemonSettings, k pb.Agent) *pb.AgentDefaults {
	return defaultsFor(st, k)
}

func (d *Daemon) settings() *pb.DaemonSettings { return d.settingsStore.Get() }
