package daemon

import (
	"context"
	"path/filepath"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
)

const (
	defaultIdleCloseMinutes = settings.DefaultIdleCloseMinutes
	minIdleCloseMinutes     = settings.MinIdleCloseMinutes
	maxIdleCloseMinutes     = settings.MaxIdleCloseMinutes
)

var (
	errCannotDisableLastAgent    = settings.ErrCannotDisableLastAgent
	errAgentDisabled             = settings.ErrAgentDisabled
	maxApprovalTimeout           = settings.MaxApprovalTimeout
	isEmptyOrchestratorSelection = settings.IsEmptyOrchestratorSelection
)

// settingsHost adapts Daemon to settings.Host.
type settingsHost struct{ d *Daemon }

func (d *Daemon) settingsMgr() *settings.Store {
	d.settingsOnce.Do(func() {
		if d.settingsStore == nil {
			d.settingsStore = settings.New(settingsHost{d})
		}
	})
	return d.settingsStore
}

func (h settingsHost) StateFile() (string, func(string) error) {
	return filepath.Join(h.d.dir, "settings.json"), h.d.syncStateDir
}

func (h settingsHost) DefaultApprovalTimeout() time.Duration {
	return h.d.cfg.ApprovalTimeout
}

func (h settingsHost) Adapters() []agent.Adapter {
	return h.d.adapterList()
}

func (h settingsHost) ResolveKind(k pb.Agent) pb.Agent {
	return resolveKind(k)
}

func (h settingsHost) DefaultsFor(st *pb.DaemonSettings, k pb.Agent) *pb.AgentDefaults {
	return defaultsFor(st, k)
}

func (d *Daemon) settingsPath() string { return d.settingsMgr().Path() }

func (d *Daemon) settings() *pb.DaemonSettings { return d.settingsMgr().Get() }

func (d *Daemon) settingsContext(ctx context.Context) (*pb.DaemonSettings, error) {
	return d.settingsMgr().GetContext(ctx)
}

func (d *Daemon) installedKinds() []pb.Agent { return settings.InstalledKinds(d.adapterList()) }

func (d *Daemon) isAgentDisabled(k pb.Agent) bool { return d.settingsMgr().IsAgentDisabled(k) }

func (d *Daemon) reconcileEnabledAgents() { d.settingsMgr().ReconcileEnabledAgents() }

func (d *Daemon) updateSettings(st *pb.DaemonSettings) (*pb.DaemonSettings, error) {
	return d.settingsMgr().UpdateSettings(st)
}

func (d *Daemon) updateSettingsReq(req *pb.UpdateSettingsRequest) (*pb.DaemonSettings, error) {
	return d.settingsMgr().Update(req)
}

func (d *Daemon) saveSettings(st *pb.DaemonSettings, write func(string, []byte) error) (*pb.DaemonSettings, error) {
	return d.settingsMgr().SaveWith(st, write)
}

func (d *Daemon) approvalTimeout() time.Duration { return d.settingsMgr().ApprovalTimeout() }

func (d *Daemon) idleCloseAfter() time.Duration { return d.settingsMgr().IdleCloseAfter() }
