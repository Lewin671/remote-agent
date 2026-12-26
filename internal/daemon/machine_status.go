package daemon

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
	"github.com/Lewin671/remote-agent/internal/i18n"
	"github.com/Lewin671/remote-agent/internal/machinestatus"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/usagestats"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

func (d *Daemon) machineRoots() map[int]string {
	out := map[int]string{}
	if d.cfg.Tmux == nil {
		return out
	}
	infos, e := d.cfg.Tmux.ListSessions()
	if e != nil {
		return out
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, i := range infos {
		if s := d.sessions[i.SessionID]; s != nil {
			s.mu.Lock()
			live := !s.meta.Exited && s.meta.Tmux == i.Name
			s.mu.Unlock()
			if live && i.PanePID > 0 {
				out[i.PanePID] = i.SessionID
			}
		}
	}
	return out
}
func (d *Daemon) machineStatus(ctx context.Context) (*pb.MachineStatus, error) {
	d.quota.noteViewed(time.Now())
	if d.statusCollector == nil {
		return nil, errors.New(i18n.MachineStatusUnavailable("zh-CN"))
	}
	s, e := d.statusCollector.Get(ctx)
	if e != nil {
		return nil, e
	}
	if guard := d.diskGuard; guard != nil {
		if disk := guard.Snapshot(); disk != nil && s.Disk != nil {
			s.Disk.EmergencyReserveBytes = disk.EmergencyReserveBytes
			s.Disk.DeferredWritesPaused = disk.DeferredWritesPaused
		}
	}
	return s, nil
}

func (h *handler) GetMachineStatus(ctx context.Context, _ *connect.Request[pb.GetMachineStatusRequest]) (*connect.Response[pb.MachineStatus], error) {
	s, e := h.d.machineStatus(ctx)
	if e != nil {
		if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
			return nil, rpcErr(e)
		}
		return nil, connect.NewError(connect.CodeUnavailable, errors.New(i18n.MachineStatusUnavailable("zh-CN")))
	}
	return connect.NewResponse(s), nil
}

func (d *Daemon) newUsageCollector() *usagestats.Collector {
	cfg := usagestats.Config{StateDir: d.dir}
	for _, spec := range RegisteredAgents {
		if spec.ConfigureUsage != nil {
			spec.ConfigureUsage(&cfg, d.cfg.Agents[spec.Kind], d.agents[spec.Kind])
		}
	}
	uc, err := usagestats.New(cfg)
	if err != nil {
		slog.Warn("init usage stats collector", "err", errClass(err))
		return nil
	}
	return uc
}

// usageService builds the usage statistics collector on first use. It has its
// own lock, separate from Daemon.mu.
type usageService struct {
	mu        sync.Mutex
	build     func() *usagestats.Collector
	collector *usagestats.Collector
	runCtx    context.Context
	wg        *sync.WaitGroup
	running   bool
	closed    bool
}

func (u *usageService) bind(ctx context.Context, wg *sync.WaitGroup) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.runCtx = ctx
	u.wg = wg
	u.closed = false
	if u.collector != nil && !u.running && ctx != nil {
		u.startLocked(u.collector)
	}
}

func (u *usageService) startLocked(uc *usagestats.Collector) {
	u.running = true
	uc.MarkBackground()
	ctx := u.runCtx
	if u.wg != nil {
		u.wg.Go(func() { uc.Run(ctx) })
	} else {
		go uc.Run(ctx)
	}
}

func (u *usageService) ensure() *usagestats.Collector {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil
	}
	if u.collector == nil {
		u.collector = u.build()
	}
	if u.collector != nil && !u.running && u.runCtx != nil {
		u.startLocked(u.collector)
	}
	return u.collector
}

// stop prevents new lazy collectors from launching background goroutines
// while Run is draining its background WaitGroup.
func (u *usageService) stop() {
	u.mu.Lock()
	u.closed = true
	u.mu.Unlock()
}

// close releases the underlying SQLite store after background goroutines exit.
func (u *usageService) close() error {
	u.mu.Lock()
	u.closed = true
	uc := u.collector
	u.collector = nil
	u.running = false
	u.mu.Unlock()
	if uc == nil {
		return nil
	}
	return uc.Close()
}

var errUsageStatsUnavailable = errors.New("usage stats unavailable")

func (d *Daemon) usageStats(ctx context.Context, req *pb.GetUsageStatsRequest) (*pb.UsageStatsResponse, error) {
	uc := d.usage.ensure()
	if uc == nil {
		return nil, errUsageStatsUnavailable
	}
	st, err := d.settingsStore.GetContext(ctx)
	var disabled []pb.Agent
	if err == nil && st != nil {
		disabled = st.DisabledAgents
	}
	return uc.Query(ctx, req, usagestats.QueryOptions{
		Installed: settings.InstalledKinds(d.adapterList()),
		Disabled:  disabled,
	})
}

func (h *handler) GetUsageStats(ctx context.Context, req *connect.Request[pb.GetUsageStatsRequest]) (*connect.Response[pb.UsageStatsResponse], error) {
	resp, err := h.d.usageStats(ctx, req.Msg)
	if err != nil {
		if errors.Is(err, errUsageStatsUnavailable) {
			return nil, connect.NewError(connect.CodeUnavailable, err)
		}
		if errors.Is(err, usagestats.ErrInvalidArgument) {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(resp), nil
}
func (d *Daemon) diskLoop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if disk, e := d.stateVolume(); e == nil {
			if e = d.diskGuard.CheckContext(ctx, disk); e != nil {
				d.logStorageFailure("reserve", e)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
func (d *Daemon) reserveSize() uint64 {
	if d.diskGuard == nil {
		return 0
	}
	return d.diskGuard.ReserveSize()
}
func (d *Daemon) diskError(err error) error {
	if !machinestatus.NoSpace(err) {
		return nil
	}
	disk, _ := d.stateVolume()
	code, message := protocol.StorageExhausted, i18n.MachineStatusStorageExhausted("zh-CN")
	if machinestatus.StateVolumeFull(disk) {
		code, message = protocol.DiskFull, i18n.MachineStatusDiskFull("zh-CN")
		if d.diskGuard != nil {
			if e := d.diskGuard.WriteFailedAt(err, disk); e != nil {
				d.logStorageFailure("reserve", e)
			}
		}
	}
	d.logStorageFailure(code, err)
	if queueAccepted(err) { // Preserve retry identity after durable queue admission.
		e := connect.NewError(connect.CodeAborted, errors.New(message))
		if detail, err := connect.NewErrorDetail(&pb.MachineError{Code: code}); err == nil {
			e.AddDetail(detail)
		}
		return outcome.UndeterminedError(e)
	}
	// This statfs check establishes the diagnostic, never execution completion.
	// Only the operation boundary can prove rejection/rollback before admission.
	e := protocol.NewMachineError(code, message)
	if outcome.IsFinalError(err) && !fileReplaced(err) {
		return outcome.FinalError(e)
	}
	return outcome.UndeterminedError(e)
}
func (d *Daemon) rpcErr(err error) error {
	if e := d.diskError(err); e != nil {
		return e
	}
	return rpcErr(err)
}
func (d *Daemon) uploadErr(err error) error {
	if e := d.diskError(err); e != nil {
		return e
	}
	return uploadErr(err)
}
func (d *Daemon) MachineDiskAlerts() []*pb.DiskStatus {
	if d.diskGuard == nil {
		return nil
	}
	return d.diskGuard.Alerts()
}
func (d *Daemon) AckMachineDiskAlert(at int64, p pb.ResourcePressure) {
	if d.diskGuard != nil {
		d.diskGuard.Ack(at, p)
	}
}

// SetPushDevices takes the number of devices the server can push to.
func (d *Daemon) SetPushDevices(n uint32) { d.schedules.SetPushDevices(n) }

// Log raw local failures at most once per category per minute. Never log status.
func (d *Daemon) logStorageFailure(code string, err error) {
	d.diskLogMu.Lock()
	if d.diskLogAt == nil {
		d.diskLogAt = map[string]time.Time{}
	}
	now := time.Now()
	if at := d.diskLogAt[code]; !at.IsZero() && now.Sub(at) < time.Minute {
		d.diskLogMu.Unlock()
		return
	}
	d.diskLogAt[code] = now
	d.diskLogMu.Unlock()
	slog.Error("machine write failed", "category", code, "err", err)
}

func (d *Daemon) stateVolume() (*pb.DiskStatus, error) {
	if d.diskVolume != nil {
		return d.diskVolume()
	}
	return machinestatus.Volume(d.dir)
}
