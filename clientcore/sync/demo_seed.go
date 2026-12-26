package sync

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func (e *Engine) clearDemoState() {
	e.demoMode = false
	e.demoHoldConnecting = false
	e.demoListError = ""
	e.demoPrefsError = ""
	e.demoSessionRetired = nil
	e.demoSessionLoadError = nil
	e.demoDirectReports = nil
	e.demoRenamedDevices = nil
	e.demoRemovedDevices = nil
	e.demoDeletedMachines = nil
}

// IsDemoMode reports whether the sync engine is currently running on SeedDemoWorld fixtures.
func (e *Engine) IsDemoMode() bool {
	return e.demoMode
}

func (e *Engine) handleSeedDemoWorld(ctx *StepContext, ev *corev1.SeedDemoWorldEvent) {
	if ev == nil || e.secEngine.Locked() {
		return
	}
	e.demoMode = true
	prevHoldConnecting := e.demoHoldConnecting
	if ev.HoldConnecting != nil {
		e.demoHoldConnecting = *ev.HoldConnecting
	}
	if ev.ClearPrefsError {
		e.demoPrefsError = ""
	}
	if ev.PrefsError != "" {
		e.demoPrefsError = ev.PrefsError
	}
	if ev.ClearListError {
		e.demoListError = ""
	}
	if ev.ListError != "" {
		e.demoListError = ev.ListError
	}
	if s := ev.Security; s != nil {
		e.security.Loaded = true
		e.security.IsMember = s.IsMember
		e.removed = s.Removed
		if s.SelfDeviceId != "" {
			e.security.SelfDeviceID = s.SelfDeviceId
		}
		e.security.AuthorityDeviceID = s.AuthorityDeviceId
		e.security.TrustedMachines = toStringSet(s.TrustedMachineIds)
		e.security.TrustedClients = toStringSet(s.TrustedClientIds)
		e.security.ArchiveMachines = toStringSet(s.ArchiveMachineIds)
		e.security.HeadEpoch = s.HeadEpoch
		e.security.LeaseEndMs = s.LeaseEndMs
		e.security.ClockSkewed = s.ClockSkewed
		e.security.RecoveryPending = s.RecoveryPending
		e.security.RecoveryReadyMs = s.RecoveryReadyMs
		e.security.RecoveryObjectsPending = s.RecoveryObjectsPending
		e.security.NetworkGen = s.NetworkGeneration
		if s.NetworkGeneration == e.networkGen || s.NetworkGeneration >= e.security.VerifiedNetGen {
			e.security.VerifiedNetGen = s.NetworkGeneration
		}
	}

	if ev.ClearDirectReports {
		e.demoDirectReports = nil
		clear(e.directReady)
		ctx.Dirty.MarkDirect()
	}
	if len(ev.DirectReports) > 0 {
		if e.demoDirectReports == nil {
			e.demoDirectReports = make(map[string]*corev1.DemoDirectReport, len(ev.DirectReports))
		}
		for _, dr := range ev.DirectReports {
			if dr == nil || dr.MachineId == "" {
				continue
			}
			if dr.Report == nil {
				delete(e.demoDirectReports, dr.MachineId)
				delete(e.directReady, dr.MachineId)
			} else {
				e.demoDirectReports[dr.MachineId] = dr
				e.directReady[dr.MachineId] = dr.Enabled && dr.Report.State == corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED
			}
		}
		ctx.Dirty.MarkDirect()
	}

	if ev.ReplaceMachines {
		clear(e.machines)
		e.machineOrderStale = true
		ctx.DemoMachinesReplaced = true
	}
	for _, mid := range ev.RemovedMachineIds {
		delete(e.machines, mid)
		e.machineOrderStale = true
		ctx.noteRemovedMachine(mid)
	}
	if ev.ReplaceSessions {
		clear(e.sessions)
		clear(e.listed)
		e.sessionOrderStale = true
		ctx.DemoSessionsReplaced = true
	}
	for _, sid := range ev.RemovedSessionIds {
		delete(e.sessions, sid)
		delete(e.listed, sid)
		delete(e.buffers, sid)
		e.sessionOrderStale = true
		ctx.noteRemovedSession(sid)
	}
	if ev.ReplaceDevices {
		clear(e.devices)
		e.invalidateDeviceNames()
	}

	seedWorld := (ev.Security == nil && len(ev.DirectReports) == 0 && !ev.ClearDirectReports && ev.ListError == "" && ev.HoldConnecting == nil) ||
		len(ev.Machines) > 0 || len(ev.Sessions) > 0 ||
		len(ev.Devices) > 0 || len(ev.RawPrefs) > 0 || len(ev.SessionEvents) > 0 ||
		ev.ReplaceMachines || ev.ReplaceSessions || ev.ReplaceDevices ||
		len(ev.RemovedMachineIds) > 0 || len(ev.RemovedSessionIds) > 0 || ev.ClearListError
	if seedWorld {
		if !e.running || e.w.World.Connection != lists.ConnConnecting {
			e.coldStartGraceExpired = true
			e.clearColdStartGrace(ctx)
		}
		if e.demoListError != "" {
			e.w.World.MachinesListed = false
			e.w.World.SessionsListed = false
			e.w.SessionListError = world.PlainReason(e.demoListError)
			e.w.World.SessionListError = e.demoListError
		} else if !e.running || e.w.World.Connection != lists.ConnConnecting {
			e.w.World.MachinesListed = true
			e.w.World.SessionsListed = true
			e.w.World.LiveLoaded = true
			e.w.SessionListError = world.Reason{}
			e.w.World.SessionListError = ""
		}
		if ev.HasMoreSessions {
			e.w.World.SessionsNext = &lists.SessionPlace{EndedMs: 1, SessionID: "z"}
			e.w.World.HasMoreSessions = true
		} else if len(ev.Sessions) > 0 || ev.ReplaceSessions {
			e.w.World.SessionsNext = nil
			e.w.World.HasMoreSessions = false
		}

		for _, m := range ev.Machines {
			if m == nil || m.MachineId == "" {
				continue
			}
			var meta *v1.MachineMeta
			if len(m.RawMeta) > 0 {
				var parsed v1.MachineMeta
				if err := proto.Unmarshal(m.RawMeta, &parsed); err == nil {
					meta = &parsed
				}
			}
			e.putMachineDecoded(ctx, decodedMachine{
				MachineID:  m.MachineId,
				Online:     m.Online,
				LastSeenMs: m.LastSeenMs,
				Meta:       meta,
			}, false, false)
		}
		for _, s := range ev.Sessions {
			if s == nil || s.SessionId == "" {
				continue
			}
			var meta *v1.Session
			if len(s.RawMeta) > 0 {
				var parsed v1.Session
				if err := proto.Unmarshal(s.RawMeta, &parsed); err == nil {
					meta = &parsed
				}
			}
			var cp *v1.LiveSnapshot
			if len(s.RawCheckpoint) > 0 {
				var parsed v1.LiveSnapshot
				if err := proto.Unmarshal(s.RawCheckpoint, &parsed); err == nil {
					cp = &parsed
				}
			}
			e.listed[s.SessionId] = true
			e.putSessionDecoded(ctx, decodedSession{
				SessionID:     s.SessionId,
				MachineID:     s.MachineId,
				LastSeq:       s.LastSeq,
				UpdatedMs:     s.UpdatedMs,
				ListedEndedMs: s.ListedEndedMs,
				Meta:          meta,
				Checkpoint:    cp,
			}, false)
		}
		if len(ev.Devices) > 0 || ev.ReplaceDevices {
			e.devicesListed = true
			if ev.ReplaceDevices {
				clear(e.devices)
			}
			e.invalidateDeviceNames()
			seen := make(map[string]bool, len(ev.Devices))
			for _, d := range ev.Devices {
				if d == nil || d.DeviceId == "" {
					continue
				}
				seen[d.DeviceId] = true
				var meta *v1.DeviceMeta
				if len(d.RawMeta) > 0 {
					var parsed v1.DeviceMeta
					if err := proto.Unmarshal(d.RawMeta, &parsed); err == nil {
						meta = &parsed
					}
				}
				e.devices[d.DeviceId] = decodedToDeviceEntry(decodedDevice{
					DeviceID:   d.DeviceId,
					Kind:       d.Kind,
					CreatedMs:  d.CreatedMs,
					LastSeenMs: d.LastSeenMs,
					Meta:       meta,
					Registered: true,
				})
			}
			for id := range e.security.TrustedClients {
				if !seen[id] {
					if _, exists := e.devices[id]; !exists {
						e.devices[id] = decodedToDeviceEntry(decodedDevice{
							DeviceID:   id,
							Kind:       v1.DeviceKind_DEVICE_KIND_CLIENT,
							Registered: false,
						})
					}
				}
			}
		}
		if len(ev.RawPrefs) > 0 {
			var prefs v1.ProjectPrefs
			if err := proto.Unmarshal(ev.RawPrefs, &prefs); err == nil {
				rev := ev.PrefsRevision
				if rev == 0 {
					rev = max(e.prefs.Revision, 1)
				}
				e.applyAccountPrefsDecoded(&decodedPrefs{
					Revision: rev,
					Prefs:    &prefs,
				}, true)
			}
		}
		for _, se := range ev.SessionEvents {
			if se == nil || se.SessionId == "" {
				continue
			}
			if se.Retired {
				if e.demoSessionRetired == nil {
					e.demoSessionRetired = make(map[string]bool)
				}
				e.demoSessionRetired[se.SessionId] = true
				if sess := e.sessions[se.SessionId]; sess != nil {
					sess.RetiredHistory = true
				}
			}
			if se.LoadError != "" {
				if e.demoSessionLoadError == nil {
					e.demoSessionLoadError = make(map[string]string)
				}
				e.demoSessionLoadError[se.SessionId] = se.LoadError
			} else if se.Replace && e.demoSessionLoadError != nil {
				delete(e.demoSessionLoadError, se.SessionId)
			}
			b := e.buffers[se.SessionId]
			if b == nil || se.Replace {
				var agent v1.Agent
				if sess := e.sessions[se.SessionId]; sess != nil && sess.Info != nil {
					agent = sess.Info.Agent
				}
				b = newEventBuffer(se.SessionId, agent, e.monoMs)
				e.buffers[se.SessionId] = b
			}
			if se.Retired {
				b.retired = true
				b.loaded = true
				b.awaitingCache = false
				b.errorReason = world.Reason{Kind: world.ReasonHistoryKeysUnavailable}
				e.bumpRev(b)
				continue
			}
			if se.LoadError != "" {
				b.loaded = true
				b.awaitingCache = false
				b.errorReason = world.PlainReason(se.LoadError)
				b.fetchErrorReason = world.PlainReason(se.LoadError)
				e.bumpRev(b)
				continue
			}
			items := make([]decodedEventItem, 0, len(se.RawEvents))
			for _, raw := range se.RawEvents {
				if len(raw) == 0 {
					continue
				}
				var item v1.Event
				if err := proto.Unmarshal(raw, &item); err != nil || item.Seq == 0 {
					continue
				}
				if se.Unavailable {
					items = append(items, decodedEventItem{
						Seq:         item.Seq,
						Unavailable: true,
						ApproxBytes: 64,
					})
					continue
				}
				items = append(items, decodedEventItem{
					Seq:         item.Seq,
					Event:       &item,
					Verified:    true,
					ApproxBytes: 128,
				})
			}
			b.loaded = true
			b.awaitingCache = false
			e.ingestDecodedEvents(ctx, se.SessionId, b, items, false, false, true, false)
		}
	} else if e.demoListError != "" {
		e.w.World.MachinesListed = false
		e.w.World.SessionsListed = false
		e.w.SessionListError = world.PlainReason(e.demoListError)
		e.w.World.SessionListError = e.demoListError
	}
	e.applyDemoMutations()
	if ev.Security != nil {
		e.pruneUntrustedCaches(ctx)
		ctx.Dirty.MarkSecurity()
	}
	if prevHoldConnecting && !e.demoHoldConnecting && e.running && e.connecting && e.legID > 0 {
		e.handleStreamReady(ctx, &corev1.StreamReadyEvent{
			LegId:        e.legID,
			ServerTimeMs: e.nowMs,
		})
	}
	e.updateLivePollers(ctx)
	ctx.Dirty.MarkAll()
	if seedWorld {
		ctx.Dirty.MarkSessionData()
	}
}

// applyDemoMutations re-applies Core-owned demo device/machine mutations after a SeedDemoWorld
// re-sync so stale shell fixtures never overwrite user renames, removals, or record deletions.
func (e *Engine) applyDemoMutations() {
	if !e.demoMode {
		return
	}
	if len(e.demoRemovedDevices) > 0 {
		e.invalidateDeviceNames()
		ids := make([]string, 0, len(e.demoRemovedDevices))
		for id := range e.demoRemovedDevices {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			wasMachine := e.security.TrustedMachines[id]
			if dev := e.devices[id]; dev != nil && dev.Kind == v1.DeviceKind_DEVICE_KIND_MACHINE {
				wasMachine = true
			}
			delete(e.devices, id)
			delete(e.security.TrustedClients, id)
			delete(e.security.TrustedMachines, id)
			delete(e.directReady, id)
			if wasMachine {
				if e.security.ArchiveMachines == nil {
					e.security.ArchiveMachines = make(map[string]bool)
				}
				e.security.ArchiveMachines[id] = true
				if m := e.machines[id]; m != nil {
					m.Archived = true
					m.Online = false
				}
				e.machineOrderStale = true
			}
		}
	}
	if len(e.demoDeletedMachines) > 0 {
		e.invalidateDeviceNames()
		mids := make([]string, 0, len(e.demoDeletedMachines))
		for mid := range e.demoDeletedMachines {
			mids = append(mids, mid)
		}
		slices.Sort(mids)
		for _, mid := range mids {
			delete(e.devices, mid)
			delete(e.machines, mid)
			delete(e.security.ArchiveMachines, mid)
			delete(e.directReady, mid)
			e.machineOrderStale = true
			for sid, sess := range e.sessions {
				if sess != nil && sess.MachineID == mid {
					delete(e.sessions, sid)
					delete(e.listed, sid)
					delete(e.buffers, sid)
					e.sessionOrderStale = true
				}
			}
		}
	}
	if len(e.demoRenamedDevices) > 0 {
		e.invalidateDeviceNames()
		ids := make([]string, 0, len(e.demoRenamedDevices))
		for id := range e.demoRenamedDevices {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			dev := e.devices[id]
			if dev == nil {
				continue
			}
			if dev.Meta == nil {
				dev.Meta = &v1.DeviceMeta{}
			}
			dev.Meta = proto.CloneOf(dev.Meta)
			dev.Meta.Name = e.demoRenamedDevices[id]
		}
	}
}

// DemoRenameDevice updates a device's display name in SeedDemoWorld mode.
func (e *Engine) DemoRenameDevice(ctx *StepContext, deviceID, name string) {
	if e == nil || !e.demoMode || deviceID == "" {
		return
	}
	if e.demoRenamedDevices == nil {
		e.demoRenamedDevices = make(map[string]string)
	}
	e.demoRenamedDevices[deviceID] = name
	dev := e.devices[deviceID]
	if dev == nil {
		return
	}
	if dev.Meta == nil {
		dev.Meta = &v1.DeviceMeta{}
	}
	dev.Meta = proto.CloneOf(dev.Meta)
	dev.Meta.Name = name
	dev.MetaRev++
	e.invalidateDeviceNames()
	ctx.Dirty.Add(true, true, false)
	ctx.Dirty.MarkDevices()
}

// DemoRemoveDevice removes a device from the SeedDemoWorld directory (archiving machines).
func (e *Engine) DemoRemoveDevice(ctx *StepContext, deviceID string) {
	if e == nil || !e.demoMode || deviceID == "" {
		return
	}
	if e.demoRemovedDevices == nil {
		e.demoRemovedDevices = make(map[string]bool)
	}
	e.demoRemovedDevices[deviceID] = true
	e.applyDemoMutations()
	ctx.Dirty.MarkAll()
}

// DemoDeleteMachineRecords removes an archived machine and its sessions in SeedDemoWorld mode.
func (e *Engine) DemoDeleteMachineRecords(ctx *StepContext, machineID string) {
	if e == nil || !e.demoMode || machineID == "" {
		return
	}
	if e.demoDeletedMachines == nil {
		e.demoDeletedMachines = make(map[string]bool)
	}
	e.demoDeletedMachines[machineID] = true
	e.applyDemoMutations()
	ctx.noteRemovedMachine(machineID)
	ctx.DemoSessionsReplaced = true
	ctx.Dirty.MarkAll()
}
