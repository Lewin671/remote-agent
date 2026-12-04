package sync

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const internalSelfDescribeActionBase uint64 = 1 << 62

// pruneUntrustedCaches emits ScheduleDeleteCacheEffect and UsageCacheRequestEffect(delete_cache=true)
// for any machine that is no longer trusted under the loaded security state (or for all known
// machines when this client has been removed / is not a member).
func (e *Engine) pruneUntrustedCaches(ctx *StepContext) {
	if ctx == nil || !e.security.Loaded {
		return
	}
	candidateSet := make(map[string]bool)
	for mid := range e.machines {
		if mid != "" {
			candidateSet[mid] = true
		}
	}
	for id, d := range e.devices {
		if id != "" && d != nil && d.Kind == v1.DeviceKind_DEVICE_KIND_MACHINE {
			candidateSet[id] = true
		}
	}
	for mid, ok := range e.security.ArchiveMachines {
		if mid != "" && ok {
			candidateSet[mid] = true
		}
	}
	if len(candidateSet) == 0 {
		return
	}

	pruneAll := e.removed || !e.security.IsMember || len(e.security.TrustedMachines) == 0
	trusted := e.security.TrustedMachines

	candidates := make([]string, 0, len(candidateSet))
	for mid := range candidateSet {
		candidates = append(candidates, mid)
	}
	slices.Sort(candidates)

	for _, mid := range candidates {
		if !pruneAll && trusted[mid] {
			delete(e.prunedUntrustedMachines, mid)
			continue
		}
		if e.prunedUntrustedMachines[mid] {
			continue
		}
		e.prunedUntrustedMachines[mid] = true
		ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleDeleteCache{
			ScheduleDeleteCache: &corev1.ScheduleDeleteCacheEffect{MachineId: mid},
		}}),
		)
		ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_UsageCacheRequest{
			UsageCacheRequest: &corev1.UsageCacheRequestEffect{
				MachineId:   mid,
				DeleteCache: true,
			},
		}}),
		)
		if pruneAll || !e.security.ArchiveMachines[mid] {
			ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheDelete{
				CacheDelete: &corev1.CacheDeleteEffect{
					Kind: &corev1.CacheDeleteEffect_DropMachineEventCachesId{DropMachineEventCachesId: mid},
				},
			}}),
			)
		}
	}
}

// maybeDescribeSelf automatically updates this client's DeviceMeta (platform and
// device description) once connected and authenticated whenever the directory
// record for self is missing platform or description.
func (e *Engine) maybeDescribeSelf(ctx *StepContext) {
	if ctx == nil || e.selfPlatform == "" || !e.running || e.removed || e.exitingAccount || e.deviceMetaUpdatesPaused {
		return
	}
	if e.w.World.Connection != lists.ConnConnected {
		return
	}
	if e.secEngine == nil || !e.secEngine.HasWorkflowBootstrapped() {
		return
	}
	if !e.security.Loaded || !e.security.IsMember || e.security.SelfDeviceID == "" {
		return
	}
	if e.selfDescribeActionID != 0 {
		return
	}
	me := e.devices[e.security.SelfDeviceID]
	if me == nil {
		return
	}
	needsUpdate := me.Meta == nil ||
		me.Meta.Platform != e.selfPlatform ||
		(me.Meta.Description == "" && e.selfDescription != "")
	if !needsUpdate {
		e.selfDescribeAttempted = false
		return
	}
	if e.selfDescribeAttempted &&
		e.selfDescribeAttemptedRev == me.MetaRev &&
		e.selfDescribeAttemptedLease == e.security.LeaseEndMs {
		return
	}
	e.selfDescribeAttempted = true
	e.selfDescribeAttemptedRev = me.MetaRev
	e.selfDescribeAttemptedLease = e.security.LeaseEndMs

	aid := internalSelfDescribeActionBase | e.allocOpID()
	e.selfDescribeActionID = aid
	effs := e.secEngine.RunWorkflow(
		e.nowMs,
		security.WorkflowRequest{
			ID:               aid,
			Kind:             security.WorkflowUpdateDeviceMeta,
			DeviceID:         e.security.SelfDeviceID,
			Platform:         e.selfPlatform,
			Description:      e.selfDescription,
			DescribeSelfOnly: true,
		},
		e.securityDeviceOffers(),
	)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}
