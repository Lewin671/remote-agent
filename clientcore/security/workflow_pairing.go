package security

import (
	"slices"
	"strings"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func (e *Engine) scheduleSecurityPollTimerDelay(delayMs int64) {
	if delayMs < 0 {
		delayMs = 0
	}
	e.out = append(e.out, lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_ScheduleTimer{ScheduleTimer: &corev1.ScheduleTimerEffect{Kind: corev1.TimerKind_TIMER_KIND_SECURITY_POLL, Key: "security-poll", DelayMs: delayMs}}}))
}

func (e *Engine) scheduleSecurityPollTimer() {
	wf := e.ensureWF()
	delay := pairPollIntervalMs
	if wf.activePoll != nil && wf.activePoll.kind == PollJoinApproved {
		delay = pairJoinApprovedPollIntervalMs
	}
	e.scheduleSecurityPollTimerDelay(delay)
}

func (e *Engine) cancelSecurityPollTimer() {
	e.out = append(e.out, lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_CancelTimer{CancelTimer: &corev1.CancelTimerEffect{Kind: corev1.TimerKind_TIMER_KIND_SECURITY_POLL, Key: "security-poll"}}}))
}

func (e *Engine) clearActivePollWithError(err error) {
	wf := e.ensureWF()
	p := wf.activePoll
	wf.activePoll = nil
	e.cancelSecurityPollTimer()
	if p != nil && err != nil {
		e.emitActionResult(p.actionID, nil, err)
		e.emitStatusChanged()
	}
}

func (e *Engine) resolveActivePoll(pairingID string, res *WorkflowResult, err error) {
	wf := e.ensureWF()
	cur := wf.activePoll
	if cur == nil || cur.pairingID != pairingID {
		return
	}
	wf.activePoll = nil
	e.cancelSecurityPollTimer()
	e.emitActionResult(cur.actionID, res, err)
	e.emitStatusChanged()
}

func (e *Engine) discardInitSlot(sess *initiatorPairingSession) {
	if sess == nil {
		return
	}
	if sess.ephemSlot != "" {
		e.reqKeyDiscard(keyEphemX, sess.ephemSlot)
		sess.ephemSlot = ""
	}
	if sess.ephemMLKemSlot != "" {
		e.reqKeyDiscard(keyEphemMLKEM, sess.ephemMLKemSlot)
		sess.ephemMLKemSlot = ""
	}
}

func (e *Engine) resetWorkflowPairingSessions() {
	wf := e.ensureWF()
	wf.joinStartGen++
	e.clearActivePollWithError(fatalWfError("canceled", WorkflowReasonPairingCanceled, ""))
	for id, s := range wf.initPairings {
		e.discardInitSlot(s)
		delete(wf.initPairings, id)
	}
	for id, s := range wf.joinPairings {
		if s != nil {
			e.discardJoinSessionKeys(s)
		}
		delete(wf.joinPairings, id)
	}
}

func (e *Engine) discardJoinSessionKeys(s *joinerPairingSession) {
	if s.ephemSlot != "" {
		e.reqKeyDiscard(keyEphemX, s.ephemSlot)
	}
	ed := ""
	if !s.reusesDeviceEd {
		ed = s.edSlot
	}
	e.discardCandidatePair(ed, s.xSlot)
	e.discardCandidatePQ(s.mlkemSlot, "")
}

func shortDeviceSuffix(id string) string {
	r := []rune(id)
	if len(r) <= 4 {
		return id
	}
	return "…" + string(r[len(r)-4:])
}

func clampRunes(s string, max int) string {
	n := 0
	for i := range s {
		if n == max {
			return s[:i]
		}
		n++
	}
	return s
}

func isGenericModelName(model string) bool {
	switch model {
	case "", "iphone", "ipad", "ipod", "ios", "android", "phone", "tablet", "mobile", "unknown":
		return true
	default:
		return false
	}
}

// deviceModelFingerprint normalizes a device's platform and model from DeviceMeta
// so that re-paired instances of the same physical device or browser match cleanly.
// specificModel is true only when platform is android/ios and an explicit hardware
// model appears after the "·" separator (excluding generic device-family fallbacks).
func deviceModelFingerprint(meta *v1.DeviceMeta) (platform, model string, specificModel bool) {
	if meta == nil {
		return "", "", false
	}
	platform = strings.ToLower(strings.TrimSpace(meta.Platform))
	desc := strings.TrimSpace(meta.Description)
	if platform == "" || desc == "" {
		return "", "", false
	}
	switch platform {
	case "android", "ios":
		// Format: "Android 15 · Pixel 3" or "iOS 18.4 · iPhone16,1".
		// Strip the OS version prefix so OS updates still match the same model.
		if idx := strings.Index(desc, "·"); idx >= 0 {
			after := strings.ToLower(strings.TrimSpace(desc[idx+len("·"):]))
			if after != "" {
				return platform, after, !isGenericModelName(after)
			}
		}
		return platform, strings.ToLower(desc), false
	default:
		// Web ("Chrome on macOS") and other coarse descriptors match candidates
		// for manual review, but never qualify for automatic default selection.
		return platform, strings.ToLower(desc), false
	}
}

func shouldDefaultSelectReplacement(specificModel bool, lastSeenMs, nowMs int64) bool {
	if !specificModel || nowMs <= 0 {
		return false
	}
	if lastSeenMs > 0 && nowMs-lastSeenMs < dayMs {
		return false
	}
	return true
}

func (e *Engine) matchReplacementCandidates(sess *initiatorPairingSession) []*corev1.SecurityPairingReplacementCandidate {
	if sess == nil || sess.candidateKind != v1.DeviceKind_DEVICE_KIND_CLIENT || sess.replacesDeviceID != "" || sess.joinerMeta == nil || e.head.Core.Epoch == 0 {
		return nil
	}
	joinPlat, joinModel, joinSpecific := deviceModelFingerprint(sess.joinerMeta)
	if joinPlat == "" || joinModel == "" {
		return nil
	}
	nowMs := e.lastNowMs
	if eff := int64(e.effectiveNow(e.lastNowMs)); eff > nowMs {
		nowMs = eff
	}
	wf := e.ensureWF()
	var out []*corev1.SecurityPairingReplacementCandidate
	for _, d := range wf.devicesSnap {
		if d.ID == "" || d.ID == e.selfDeviceID || d.ID == e.head.Core.AuthorityID || d.ID == sess.candidateID {
			continue
		}
		if d.Kind != v1.DeviceKind_DEVICE_KIND_CLIENT {
			continue
		}
		if _, live := e.head.Core.Member(d.ID); !live {
			continue
		}
		dp, dm, devSpecific := deviceModelFingerprint(d.Meta)
		if dp != joinPlat || dm != joinModel {
			continue
		}
		desc := ""
		displayName := ""
		if d.Meta != nil {
			desc = clampRunes(strings.TrimSpace(d.Meta.Description), 120)
			displayName = clampRunes(strings.TrimSpace(d.Meta.Name), 120)
		}
		if displayName == "" {
			displayName = desc
		}
		if displayName == "" {
			displayName = shortDeviceSuffix(d.ID)
		}
		out = append(out, &corev1.SecurityPairingReplacementCandidate{
			DeviceId:        d.ID,
			DisplayName:     displayName,
			Description:     desc,
			ShortId:         shortDeviceSuffix(d.ID),
			LastSeenMs:      d.LastSeenMs,
			DefaultSelected: shouldDefaultSelectReplacement(joinSpecific && devSpecific, d.LastSeenMs, nowMs),
		})
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].DeviceId < out[j-1].DeviceId; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func (e *Engine) initiatorSessionToProto(s *initiatorPairingSession) *corev1.SecurityPairingInfo {
	if s == nil {
		return nil
	}
	info := &corev1.SecurityPairingInfo{
		PairingId:             s.pairingID,
		Code:                  s.code,
		Url:                   s.url,
		ExpiresMs:             s.expiresMs,
		SasEmoji:              slices.Clone(s.sasEmoji),
		JoinerKind:            s.candidateKind,
		Joined:                s.joined,
		Approved:              s.approved,
		Delivered:             s.delivered,
		JoinerMetaReceived:    s.joinerMetaReceived,
		ReplacementCandidates: s.replacementCandidates,
	}
	if s.joinerMeta != nil {
		info.JoinerDescription = clampRunes(strings.TrimSpace(s.joinerMeta.Description), 120)
	}
	return info
}

func joinerSessionToProto(s *joinerPairingSession) *corev1.SecurityPairingInfo {
	if s == nil {
		return nil
	}
	return &corev1.SecurityPairingInfo{
		PairingId: s.pairingID, Code: s.code, SasEmoji: slices.Clone(s.sasEmoji),
		JoinerKind: v1.DeviceKind_DEVICE_KIND_CLIENT, Joined: true, Registering: s.registering,
	}
}

const (
	startPairSync uint8 = iota
	startPairListMachines
	startPairEntropy
	startPairKeyGen
	startPairKeyGenMLKEM
	startPairCreateRPC
)

type startPairingTask struct {
	taskBase
	webOrigin, replacesDeviceID, server, ephemSlot, ephemMLKemSlot string
	trust, ephemXPub, ephemPub, commit                             []byte
	initNonce                                                      [32]byte
	pairingVersion                                                 uint32
	hasEphem, hasEphemMLKem                                        bool
}

func (t *startPairingTask) onError(e *Engine, err error) {
	if t.hasEphem {
		e.reqKeyDiscard(keyEphemX, t.ephemSlot)
	}
	if t.hasEphemMLKem {
		e.reqKeyDiscard(keyEphemMLKEM, t.ephemMLKemSlot)
	}
	e.failTarget(t.target, err)
}

func (t *startPairingTask) beginCreate(e *Engine) {
	t.stage = startPairEntropy
	e.waitEntropy(96, t, 0)
}

func (t *startPairingTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case startPairSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if ev.kind == evStart {
			if wf.pendingOp != nil {
				return newWfError("pending", WorkflowReasonFinishCurrentOpFirst)
			}
			e.syncStates(false, "", parentTarget(t, 0))
			return nil
		}
		if !e.isAuthority() || wf.record == nil {
			return devicesec.ErrUntrusted
		}
		server := e.effectiveServer()
		var acctPub []byte
		if len(wf.record.AccountPublicKey) == 32 {
			acctPub = wf.record.AccountPublicKey
		} else if prof := wf.publicProfiles[PublicProfileStorageKey(server, e.pin)]; prof != nil {
			acctPub = prof.AccountPublicKey[:]
		}
		if len(acctPub) != 32 {
			return newWfError("invalid", WorkflowReasonAccountPubKeyMissing)
		}
		trust, err := devicesec.PairTrustDescriptor(e.pin, e.selfDeviceID)
		if err != nil {
			return err
		}
		t.server, t.trust = server, trust
		if t.replacesDeviceID != "" {
			if _, live := e.head.Core.Member(t.replacesDeviceID); live || !slices.Contains(e.head.Core.Removed, t.replacesDeviceID) {
				return devicesec.ErrUntrusted
			}
			var wasMachine bool
			for _, s := range e.states {
				if m, ok := s.Core.Member(t.replacesDeviceID); ok && m.Kind == devicesec.Machine {
					wasMachine = true
					break
				}
			}
			if !wasMachine {
				return devicesec.ErrUntrusted
			}
			t.stage = startPairListMachines
			e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES, server, t.fgGen, &v1.ListMachinesRequest{}, parentTarget(t, 0))
			return nil
		}
		t.beginCreate(e)
	case startPairListMachines:
		var lmr v1.ListMachinesResponse
		if proto.Unmarshal(ev.bytes, &lmr) != nil {
			return devicesec.ErrInvalid
		}
		var hasArchive bool
		for _, m := range lmr.Machines {
			if m != nil && m.Id == t.replacesDeviceID {
				hasArchive = true
				break
			}
		}
		if !hasArchive {
			return newWfError("not_found", WorkflowReasonComputerArchiveDeleted)
		}
		t.beginCreate(e)
	case startPairEntropy:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		tok := e.nextWorkflowToken()
		t.ephemSlot = "pair-init-" + tok
		if e.head.Core.IsPQ() {
			t.pairingVersion = 2
			t.ephemMLKemSlot = "pair-init-mlkem-" + tok
			if !e.readRandom(t.initNonce[:]) {
				return ErrNeedEntropy
			}
		} else {
			t.pairingVersion = 1
		}
		t.stage = startPairKeyGen
		e.waitKeyGen(keyEphemX, t.ephemSlot, false, t, 0)
	case startPairKeyGen:
		t.hasEphem = true
		if len(ev.bytes) != 32 {
			return devicesec.ErrInvalid
		}
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if t.pairingVersion == 2 {
			t.ephemXPub = slices.Clone(ev.bytes)
			t.stage = startPairKeyGenMLKEM
			e.waitKeyGen(keyEphemMLKEM, t.ephemMLKemSlot, false, t, 0)
			return nil
		}
		commit := devicesec.PairDomainCommit(ev.bytes, t.trust)
		t.ephemPub, t.commit, t.stage = ev.bytes, commit, startPairCreateRPC
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_CREATE_PAIRING, t.server, t.fgGen, &v1.CreatePairingRequest{Commit: commit, PairingVersion: 1}, parentTarget(t, 0))
	case startPairKeyGenMLKEM:
		t.hasEphemMLKem = true
		if len(ev.bytes) != devicesec.MLKEM768PublicKeySize {
			return devicesec.ErrInvalid
		}
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		pkI := make([]byte, 0, devicesec.MLKEM768HybridPublicSize)
		pkI = append(pkI, ev.bytes...)
		pkI = append(pkI, t.ephemXPub...)
		commit := devicesec.PairPQCommit(pkI, t.trust, t.initNonce)
		t.ephemPub, t.commit, t.stage = pkI, commit, startPairCreateRPC
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_CREATE_PAIRING, t.server, t.fgGen, &v1.CreatePairingRequest{
			Commit:          commit,
			PairingVersion:  2,
			InitiatorPublic: pkI,
			Trust:           t.trust,
		}, parentTarget(t, 0))
	case startPairCreateRPC:
		var resp v1.CreatePairingResponse
		if proto.Unmarshal(ev.bytes, &resp) != nil || resp.PairingId == "" || resp.Code == "" {
			return devicesec.ErrInvalid
		}
		if len(resp.ApproverPublicKey) > 0 && wf.deviceEdPresent && !sameBytes(resp.ApproverPublicKey, wf.deviceEdPub) {
			return devicesec.ErrUntrusted
		}
		var commitArr [32]byte
		copy(commitArr[:], t.commit)
		sess := &initiatorPairingSession{
			pairingID: resp.PairingId, pairingVersion: t.pairingVersion, code: resp.Code, url: FormatPairLink(t.webOrigin, t.server, resp.Code, commitArr),
			server: t.server, expiresMs: resp.ExpiresMs, ephemSlot: t.ephemSlot, ephemMLKemSlot: t.ephemMLKemSlot,
			ephemPub: slices.Clone(t.ephemPub), initNonce: t.initNonce, commit: slices.Clone(t.commit),
			trust: t.trust, replacesDeviceID: t.replacesDeviceID,
		}
		wf.initPairings[resp.PairingId] = sess
		e.okTarget(t.target, &WorkflowResult{Pairing: e.initiatorSessionToProto(sess)})
	}
	return nil
}

const (
	pollInitGet uint8 = iota
	pollInitAgree
	pollInitReveal
	pollInitRemoveOld
)

type pollPairingInitiatorTask struct {
	taskBase
	pairingID, candID string
	sess              *initiatorPairingSession
	st                *v1.GetPairingResponse
	ps                *devicesec.PairSecrets
}

func (e *Engine) startPollPairingInitiator(fgGen uint64, pairingID string, target taskTarget) {
	e.stepTask(&pollPairingInitiatorTask{pairingID: pairingID}, &secEvent{kind: evStart, fgGen: fgGen, target: target})
}

func (t *pollPairingInitiatorTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil && t.stage != pollInitGet && t.stage != pollInitRemoveOld {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case pollInitGet:
		if ev.kind == evStart {
			if err := e.checkFG(t.fgGen); err != nil {
				return err
			}
			sess := wf.initPairings[t.pairingID]
			if sess == nil {
				return newWfError("not_found", WorkflowReasonPairingExpiredOrCanceled)
			}
			if !e.isAuthority() {
				return devicesec.ErrUntrusted
			}
			t.sess = sess
			e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING, sess.server, t.fgGen, &v1.GetPairingRequest{PairingId: t.pairingID}, parentTarget(t, 0))
			return nil
		}
		sess := t.sess
		if ev.rpcErr != nil {
			if ev.rpcErr.isPairingGone() {
				e.discardInitSlot(sess)
				delete(wf.initPairings, t.pairingID)
				return fatalWfError("canceled", WorkflowReasonPairingExpiredOrCanceled, "")
			}
			return ev.err
		} else if ev.err != nil {
			return ev.err
		}
		var st v1.GetPairingResponse
		if proto.Unmarshal(ev.bytes, &st) != nil {
			return devicesec.ErrInvalid
		}
		switch st.State {
		case v1.PairingState_PAIRING_STATE_CANCELED:
			e.discardInitSlot(sess)
			delete(wf.initPairings, t.pairingID)
			return fatalWfError("canceled", WorkflowReasonPairingExpiredOrCanceled, "")
		case v1.PairingState_PAIRING_STATE_DELIVERED:
			e.discardInitSlot(sess)
			sess.delivered, sess.approved, sess.joined = true, true, true
			ids := e.pendingRemoveDeviceIDs()
			if len(ids) == 0 && len(sess.removeDeviceIDs) > 0 {
				ids = sess.removeDeviceIDs
			}
			sess.removeDeviceIDs = nil
			if len(ids) > 0 {
				delete(wf.initPairings, t.pairingID)
				t.stage = pollInitRemoveOld
				e.startRemoveDeviceList(t.fgGen, ids, parentTarget(t, 0))
				return nil
			}
			delete(wf.initPairings, t.pairingID)
		case v1.PairingState_PAIRING_STATE_JOINED:
			if sess.joined {
				break
			}
			if len(st.DevicePublicKey) != 32 || len(st.DeviceHpkePublicKey) != 32 ||
				(st.JoinerKind != v1.DeviceKind_DEVICE_KIND_MACHINE && st.JoinerKind != v1.DeviceKind_DEVICE_KIND_CLIENT) ||
				(sess.replacesDeviceID != "" && st.JoinerKind != v1.DeviceKind_DEVICE_KIND_MACHINE) {
				return devicesec.ErrUntrusted
			}
			candID := devicesec.ID(st.DevicePublicKey)
			if !devicesec.IsDeviceID(candID) || candID == e.selfDeviceID || slices.Contains(e.head.Core.Removed, candID) {
				return devicesec.ErrUntrusted
			}
			if existing, ok := e.head.Core.Member(candID); ok {
				if existing.Kind != devicesec.Kind(st.JoinerKind) || !sameBytes(existing.EdPublic[:], st.DevicePublicKey) || sess.replacesDeviceID != "" {
					return devicesec.ErrUntrusted
				}
			}
			if sess.pairingVersion == 2 {
				if len(st.JoinerKemEnc) != devicesec.MLKEM768HybridEncSize || len(st.JoinerNonce) != 32 || len(st.DeviceMlkemPublicKey) != devicesec.MLKEM768PublicKeySize {
					return devicesec.ErrUntrusted
				}
				info := devicesec.PairPQHPKEInfo(
					sess.pairingID, sess.commit, sess.ephemPub, sess.trust,
					int32(st.JoinerKind), st.DevicePublicKey, st.DeviceHpkePublicKey, st.DeviceMlkemPublicKey,
				)
				t.st, t.candID, t.stage = &st, candID, pollInitAgree
				e.waitAgreeHybrid(keyEphemX, sess.ephemSlot, keyEphemMLKEM, sess.ephemMLKemSlot, st.JoinerKemEnc, info, []byte(devicesec.PQPairExportLabel), t, 0)
				return nil
			}
			if len(st.JoinerPublic) != 32 {
				return devicesec.ErrUntrusted
			}
			var peerX32 [32]byte
			copy(peerX32[:], st.JoinerPublic)
			t.st, t.candID, t.stage = &st, candID, pollInitAgree
			e.waitAgree(keyEphemX, sess.ephemSlot, peerX32, false, t, 0)
			return nil
		case v1.PairingState_PAIRING_STATE_REVEALED:
			if !sess.joinerMetaReceived && st.JoinerMeta != nil && len(sess.pairKey) == 32 {
				if dm := openJoinerMetaEnvelope(sess.pairKey, sess.pairingID, sess.pairingVersion, st.JoinerMeta); dm != nil {
					sess.joinerMeta = dm
					sess.joinerMetaReceived = true
					sess.replacementCandidates = e.matchReplacementCandidates(sess)
				}
			}
		case v1.PairingState_PAIRING_STATE_APPROVED:
			sess.approved, sess.joined = true, true
		}
		e.okTarget(t.target, &WorkflowResult{Pairing: e.initiatorSessionToProto(sess)})
	case pollInitAgree:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		sess := t.sess
		if sess.pairingVersion == 2 {
			var rJ [32]byte
			copy(rJ[:], t.st.JoinerNonce)
			transcript := devicesec.PairPQTranscript(
				sess.pairingID, sess.commit, sess.ephemPub, sess.trust, t.st.JoinerKemEnc,
				int32(t.st.JoinerKind), t.st.DevicePublicKey, t.st.DeviceHpkePublicKey, t.st.DeviceMlkemPublicKey,
			)
			ps, err := devicesec.DerivePQPairSecrets(ev.bytes, transcript, sess.initNonce, rJ)
			if err != nil {
				return err
			}
			t.ps, t.stage = ps, pollInitReveal
			e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_REVEAL_PAIRING, sess.server, t.fgGen, &v1.RevealPairingRequest{
				PairingId:      sess.pairingID,
				InitiatorNonce: slices.Clone(sess.initNonce[:]),
			}, parentTarget(t, 0))
			return nil
		}
		transcript := devicesec.PairDomainTranscript(sess.pairingID, sess.ephemPub, t.st.JoinerPublic, t.st.DevicePublicKey, t.st.DeviceHpkePublicKey, int32(t.st.JoinerKind), sess.trust)
		ps, err := devicesec.DerivePairSecrets(ev.bytes, transcript)
		if err != nil {
			return err
		}
		t.ps, t.stage = ps, pollInitReveal
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_REVEAL_PAIRING, sess.server, t.fgGen, &v1.RevealPairingRequest{
			PairingId: sess.pairingID, InitiatorPublic: slices.Clone(sess.ephemPub), Trust: slices.Clone(sess.trust),
		}, parentTarget(t, 0))
	case pollInitReveal:
		sess := t.sess
		e.discardInitSlot(sess)
		sess.joined = true
		sess.candidateID, sess.candidateEd, sess.candidateX = t.candID, slices.Clone(t.st.DevicePublicKey), slices.Clone(t.st.DeviceHpkePublicKey)
		sess.candidateMLKEM = slices.Clone(t.st.DeviceMlkemPublicKey)
		sess.candidateKind, sess.pairKey, sess.sasEmoji = t.st.JoinerKind, slices.Clone(t.ps.Key), t.ps.Emoji()
		if t.st.JoinerKind != v1.DeviceKind_DEVICE_KIND_CLIENT {
			sess.joinerMetaReceived = true
		}
		e.okTarget(t.target, &WorkflowResult{Pairing: e.initiatorSessionToProto(sess)})
	case pollInitRemoveOld:
		e.okTarget(t.target, &WorkflowResult{Pairing: e.initiatorSessionToProto(t.sess)})
	}
	return nil
}

const joinerMetaHeaderSeq uint64 = 1

func sealJoinerMetaEnvelope(pairKey, nonce []byte, pairingID string, pairingVersion uint32, meta *v1.DeviceMeta) *v1.Envelope {
	if len(pairKey) != 32 || len(nonce) != 12 || pairingID == "" || meta == nil {
		return nil
	}
	plain, err := proto.Marshal(meta)
	if err != nil || len(plain) == 0 {
		return nil
	}
	ver := uint32(1)
	if pairingVersion == 2 {
		ver = 2
	}
	hdrBytes, err := proto.Marshal((&v1.Header{
		Version:     ver,
		Kind:        v1.PayloadKind_PAYLOAD_KIND_PAIRING,
		RequestId:   pairingID,
		Seq:         joinerMetaHeaderSeq,
		Compression: v1.Compression_COMPRESSION_NONE,
	}))
	if err != nil {
		return nil
	}
	ct, err := sealPairingEnvelopeAESGCM(pairKey, nonce, hdrBytes, plain)
	if err != nil {
		return nil
	}
	return &v1.Envelope{Header: hdrBytes, Nonce: slices.Clone(nonce), Ciphertext: ct}
}

func openJoinerMetaEnvelope(pairKey []byte, pairingID string, pairingVersion uint32, env *v1.Envelope) *v1.DeviceMeta {
	if len(pairKey) != 32 || pairingID == "" || env == nil || devicesec.HasUnknownFields(env) {
		return nil
	}
	wantVer := uint32(1)
	if pairingVersion == 2 {
		wantVer = 2
	}
	var hdr v1.Header
	if devicesec.UnmarshalKnown(env.Header, &hdr) != nil || hdr.Version != wantVer || hdr.Kind != v1.PayloadKind_PAYLOAD_KIND_PAIRING || hdr.RequestId != pairingID || hdr.Seq != joinerMetaHeaderSeq || hdr.Compression != v1.Compression_COMPRESSION_NONE {
		return nil
	}
	plain, err := openPairingEnvelopeAESGCM(pairKey, env.Nonce, env.Header, env.Ciphertext)
	if err != nil {
		return nil
	}
	var dm v1.DeviceMeta
	if proto.Unmarshal(plain, &dm) != nil {
		return nil
	}
	return &dm
}

const (
	remListRun uint8 = iota
	remListPersist
)

type removeDeviceListTask struct {
	stage  uint8
	fgGen  uint64
	ids    []string
	curID  string
	failed []string
	target taskTarget
}

func (t *removeDeviceListTask) cancelOnClear(e *Engine, seenActions map[uint64]bool) {
	e.cancelTargetForClear(t.target, seenActions)
}

func (e *Engine) startRemoveDeviceList(fgGen uint64, ids []string, target taskTarget) {
	e.ensureWF().removingOldDevices = true
	t := &removeDeviceListTask{stage: remListRun, fgGen: fgGen, ids: slices.Clone(ids), target: target}
	t.next(e)
}

func (t *removeDeviceListTask) next(e *Engine) {
	for len(t.ids) > 0 {
		id := t.ids[0]
		t.ids = t.ids[1:]
		if id == "" || id == e.selfDeviceID || id == e.head.Core.AuthorityID {
			continue
		}
		if m, live := e.head.Core.Member(id); !live || m.Kind != devicesec.Client {
			continue
		}
		t.curID = id
		e.stepTask(&removeDeviceTask{id: id}, &secEvent{kind: evStart, fgGen: t.fgGen, target: parentTarget(t, 0)})
		return
	}
	t.curID = ""
	if e.ensureWF().record != nil {
		t.stage = remListPersist
		e.installRecordCAS(nil, nil, nil, nil, 0, setPendingRemovePatch(t.failed), parentTarget(t, 0))
		return
	}
	e.ensureWF().removingOldDevices = false
	e.emitStatusChanged()
	e.okTarget(t.target, nil)
}

func (t *removeDeviceListTask) step(e *Engine, ev *secEvent) error {
	if t.stage == remListPersist {
		e.ensureWF().removingOldDevices = false
		e.emitStatusChanged()
		e.okTarget(t.target, nil)
		return nil
	}
	// Record any device that failed to remove so it stays persisted in the
	// security record for retry/notice, while continuing with remaining IDs.
	if ev != nil && ev.err != nil && t.curID != "" {
		t.failed = append(t.failed, t.curID)
	}
	t.curID = ""
	t.next(e)
	return nil
}

const (
	approvePairSync uint8 = iota
	approvePairClaim
	approvePairResume
	approvePairRemoveOld
)

type approvePairingTask struct {
	taskBase
	pairingID       string
	sasConfirmed    bool
	removeDeviceIDs []string
	sess            *initiatorPairingSession
}

func (t *approvePairingTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil && t.stage != approvePairResume && t.stage != approvePairRemoveOld {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case approvePairSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if ev.kind == evStart {
			if !t.sasConfirmed {
				return newWfError("invalid", WorkflowReasonConfirmPatternsBeforeApproving)
			}
			sess := wf.initPairings[t.pairingID]
			if sess == nil || !sess.joined || len(sess.pairKey) != 32 || len(sess.candidateEd) != 32 || len(sess.candidateX) != 32 {
				return devicesec.ErrStale
			}
			if wf.pendingOp != nil {
				return newWfError("pending", WorkflowReasonFinishCurrentOpFirst)
			}
			t.sess = sess
			e.syncStates(false, "", parentTarget(t, 0))
			return nil
		}
		if !e.isAuthority() {
			return devicesec.ErrUntrusted
		}
		sess := t.sess
		allowed := make(map[string]bool, len(sess.replacementCandidates))
		for _, cand := range sess.replacementCandidates {
			if cand != nil && cand.DeviceId != "" {
				allowed[cand.DeviceId] = true
			}
		}
		var toRemove []string
		seenRemove := make(map[string]bool, len(t.removeDeviceIDs))
		for _, id := range t.removeDeviceIDs {
			if id == "" || id == e.selfDeviceID || id == e.head.Core.AuthorityID || id == sess.candidateID || !allowed[id] {
				return devicesec.ErrInvalid
			}
			member, live := e.head.Core.Member(id)
			if !live || member.Kind != devicesec.Client {
				return devicesec.ErrInvalid
			}
			if seenRemove[id] {
				continue
			}
			seenRemove[id] = true
			toRemove = append(toRemove, id)
		}
		sess.removeDeviceIDs = toRemove
		exp := sess.expiresMs
		if e.lastNowMs > 0 && (exp == 0 || exp > e.lastNowMs+maxPairWindowMs) {
			exp = e.lastNowMs + maxPairWindowMs
		}
		hh := e.headHash
		t.stage = approvePairClaim
		op := e.newPreparedOp(sess.server, e.selfDeviceID, PendingOpKindState, PendingOpActionPair, hh)
		op.TargetDeviceID = sess.candidateID
		op.Pair = &PersistedOpPair{
			PairingID: sess.pairingID, CandidateID: sess.candidateID, CandidateEd: slices.Clone(sess.candidateEd),
			CandidateX: slices.Clone(sess.candidateX), CandidateMLKEM: slices.Clone(sess.candidateMLKEM),
			CandidateKind: uint32(sess.candidateKind), PairingVersion: sess.pairingVersion,
			PairKey: slices.Clone(sess.pairKey), ExpiresMs: exp, ReplacesDeviceID: sess.replacesDeviceID,
			RemoveDeviceIDs: slices.Clone(toRemove),
		}
		e.claimOperationCAS(op, &hh, e.selfDeviceID, parentTarget(t, 0))
	case approvePairClaim:
		t.stage = approvePairResume
		e.startResumePendingOp(t.fgGen, parentTarget(t, 0))
	case approvePairResume:
		if ev.err != nil {
			e.completeTarget(t.target, &secEvent{wfRes: ev.wfRes, err: ev.err})
			return nil
		}
		t.sess.approved = true
		pairPending := wf.pendingOp != nil && wf.pendingOp.Kind == PendingOpKindState && wf.pendingOp.Pair != nil && wf.pendingOp.Pair.PairingID == t.pairingID
		if !pairPending {
			if len(t.sess.removeDeviceIDs) > 0 {
				ids := t.sess.removeDeviceIDs
				t.sess.removeDeviceIDs = nil
				t.stage = approvePairRemoveOld
				e.startRemoveDeviceList(t.fgGen, ids, parentTarget(t, 0))
				return nil
			}
			t.sess.delivered = true
			delete(wf.initPairings, t.pairingID)
		}
		e.okTarget(t.target, &WorkflowResult{Pairing: e.initiatorSessionToProto(t.sess)})
	case approvePairRemoveOld:
		t.sess.delivered = true
		delete(wf.initPairings, t.pairingID)
		e.okTarget(t.target, &WorkflowResult{Pairing: e.initiatorSessionToProto(t.sess)})
	}
	return nil
}

const (
	finishPairResume uint8 = iota
	finishPairRemoveOld
)

type finishPairingDeliveryTask struct {
	taskBase
	pairingID, pid string
	sess           *initiatorPairingSession
}

func (t *finishPairingDeliveryTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	wf := e.ensureWF()
	if t.stage == finishPairRemoveOld {
		if t.sess != nil {
			t.sess.delivered, t.sess.approved = true, true
			delete(wf.initPairings, t.pid)
		}
		e.okTarget(t.target, &WorkflowResult{Pairing: e.initiatorSessionToProto(t.sess)})
		return nil
	}
	if ev.kind == evStart {
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if op := wf.pendingOp; op != nil && op.Kind == PendingOpKindState && op.Pair != nil && (t.pairingID == "" || op.Pair.PairingID == t.pairingID) {
			t.pid = op.Pair.PairingID
			e.startResumePendingOp(t.fgGen, parentTarget(t, 0))
			return nil
		}
		e.startPollPairingInitiator(t.fgGen, t.pairingID, t.target)
		return nil
	}
	if ev.err != nil {
		e.completeTarget(t.target, &secEvent{wfRes: ev.wfRes, err: ev.err})
		return nil
	}
	sess := wf.initPairings[t.pid]
	pairPending := wf.pendingOp != nil && wf.pendingOp.Kind == PendingOpKindState && wf.pendingOp.Pair != nil && wf.pendingOp.Pair.PairingID == t.pid
	if !pairPending {
		if sess != nil && len(sess.removeDeviceIDs) > 0 {
			ids := sess.removeDeviceIDs
			sess.removeDeviceIDs = nil
			t.sess = sess
			t.stage = finishPairRemoveOld
			e.startRemoveDeviceList(t.fgGen, ids, parentTarget(t, 0))
			return nil
		}
		if sess != nil {
			sess.delivered, sess.approved = true, true
			delete(wf.initPairings, t.pid)
		} else {
			sess = &initiatorPairingSession{pairingID: t.pid, approved: true, delivered: true}
		}
	}
	e.okTarget(t.target, &WorkflowResult{Pairing: e.initiatorSessionToProto(sess)})
	return nil
}

const (
	cancelInitStart uint8 = iota
	cancelInitRPC
	cancelInitClear
)

type cancelPairingInitiatorTask struct {
	taskBase
	pairingID string
}

func (t *cancelPairingInitiatorTask) cleanupDraft(e *Engine) {
	if op := e.ensureWF().pendingOp; op != nil && op.Pair != nil && op.Pair.PairingID == t.pairingID && op.Phase == PendingOpPhasePrepared && len(op.Signed) == 0 {
		t.stage = cancelInitClear
		e.clearOperationCAS(op, parentTarget(t, 0))
		return
	}
	e.okTarget(t.target, nil)
}

func (t *cancelPairingInitiatorTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil && t.stage == cancelInitStart {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case cancelInitStart:
		sess := wf.initPairings[t.pairingID]
		e.discardInitSlot(sess)
		delete(wf.initPairings, t.pairingID)
		srv := e.effectiveServer()
		if sess != nil && sess.server != "" {
			srv = sess.server
		}
		if srv == "" {
			t.cleanupDraft(e)
			return nil
		}
		t.stage = cancelInitRPC
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_CANCEL_PAIRING, srv, 0, &v1.CancelPairingRequest{PairingId: t.pairingID}, parentTarget(t, 0))
	case cancelInitRPC:
		t.cleanupDraft(e)
	case cancelInitClear:
		e.okTarget(t.target, nil)
	}
	return nil
}

const (
	joinStartEntropy uint8 = iota
	joinStartKeyEd
	joinStartKeyX
	joinStartKeyMLKEM
	joinStartPeek
	joinStartKeyEphem
	joinStartEncapPQ
	joinStartSaveCand
	joinStartRPC
)

type startJoinPairingTask struct {
	taskBase
	joinGen                                            uint64
	server, code, edSlot, xSlot, mlkemSlot, ephemSlot  string
	platform, description                              string
	commitHint, edPub, xPub, mlkemPub, ephemPub        []byte
	joinerKemEnc, joinerKemSS                          []byte
	joinerNonce                                        [32]byte
	pairingVersion                                     uint32
	initPin                                            devicesec.Pin
	initApprover                                       string
	existingRepair                                     bool
	peekResp                                           *v1.PeekPairingResponse
	cleanLevel                                         uint8 // 0:none 1:ed 2:ed+x 3:ed+x+mlkem 4:+ephem 5:deleteCand+all
}

func (t *startJoinPairingTask) discardSlots(e *Engine, lvl uint8) {
	if lvl >= 4 && t.ephemSlot != "" {
		e.reqKeyDiscard(keyEphemX, t.ephemSlot)
	}
	if lvl >= 5 && t.peekResp != nil && t.peekResp.PairingId != "" {
		e.fireDeleteStorage(bktCand, PairingCandidateStorageKey(t.server, t.peekResp.PairingId))
	}
	ed, x, mlkem := "", "", ""
	if lvl >= 1 && !t.existingRepair {
		ed = t.edSlot
	}
	if lvl >= 2 {
		x = t.xSlot
	}
	if lvl >= 3 {
		mlkem = t.mlkemSlot
	}
	e.discardCandidatePair(ed, x)
	e.discardCandidatePQ(mlkem, "")
}

func (t *startJoinPairingTask) onError(e *Engine, err error) {
	zeroBytes(t.joinerKemSS)
	t.discardSlots(e, t.cleanLevel)
	e.failTarget(t.target, err)
}

func (t *startJoinPairingTask) genXAndMLKEM(e *Engine, edPub []byte) {
	t.edPub, t.cleanLevel, t.stage = edPub, 1, joinStartKeyX
	e.waitKeyGen(keyCandX, t.xSlot, true, t, 0)
}

func (t *startJoinPairingTask) saveCandidate(e *Engine) error {
	candBytes, err := (&PersistedPairingCandidate{
		Server: t.server, PairingID: t.peekResp.PairingId, EdSlot: t.edSlot, XSlot: t.xSlot, MLKemSlot: t.mlkemSlot,
		EdPublic: slices.Clone(t.edPub), XPublic: slices.Clone(t.xPub), MLKemPublic: slices.Clone(t.mlkemPub), ReusesDeviceEd: t.existingRepair,
	}).Encode()
	if err != nil {
		return err
	}
	t.stage = joinStartSaveCand
	e.writeStorageCAS(bktCand, PairingCandidateStorageKey(t.server, t.peekResp.PairingId), "", e.nextWorkflowToken(), false, candBytes, t)
	return nil
}

func (e *Engine) startJoinPairingAction(actionID uint64, req WorkflowRequest) {
	wf := e.ensureWF()
	rawServer, code, commitHint := req.Server, strings.ReplaceAll(strings.TrimSpace(req.Code), " ", ""), slices.Clone(req.CommitHint)
	if strings.TrimSpace(req.RawLink) != "" {
		lc, ls, lh, ok := ParsePairLink(req.RawLink)
		if !ok {
			e.emitActionResult(actionID, nil, newWfError("invalid", WorkflowReasonInvalidPairingKey))
			return
		}
		code, rawServer = lc, ls
		if len(lh) == 32 {
			commitHint = lh
		}
	}
	server, err := CheckServerURL(rawServer)
	if err != nil {
		e.emitActionResult(actionID, nil, err)
		return
	}
	if code == "" {
		e.emitActionResult(actionID, nil, devicesec.ErrInvalid)
		return
	}
	if wf.bootstrapInvalid || wf.pendingOp != nil || wf.regIntent != nil {
		e.emitActionResult(actionID, nil, newWfError("pending", WorkflowReasonFinishCurrentOpFirst))
		return
	}
	if len(commitHint) != 0 && len(commitHint) != 32 {
		e.emitActionResult(actionID, nil, devicesec.ErrUntrusted)
		return
	}
	if req.ExistingRepair {
		if (req.ExistingServer != "" && req.ExistingServer != server) || wf.record == nil || wf.record.Server != server || !wf.deviceEdPresent || len(wf.deviceEdPub) != 32 {
			e.emitActionResult(actionID, nil, devicesec.ErrUntrusted)
			return
		}
	} else if wf.record != nil && wf.record.Member {
		e.emitActionResult(actionID, nil, devicesec.ErrStale)
		return
	}
	wf.joinStartGen++
	e.clearActivePollWithError(fatalWfError("canceled", WorkflowReasonPairingCanceled, ""))
	for id, old := range wf.joinPairings {
		if old != nil {
			e.discardJoinSessionKeys(old)
		}
		delete(wf.joinPairings, id)
	}
	e.waitEntropy(96, &startJoinPairingTask{
		taskBase: taskBase{target: actionTarget(actionID, targetAction)}, joinGen: wf.joinStartGen, server: server, code: code,
		platform: strings.TrimSpace(req.Platform), description: strings.TrimSpace(req.Description),
		commitHint: commitHint, existingRepair: req.ExistingRepair,
	}, 0)
}

func (t *startJoinPairingTask) step(e *Engine, ev *secEvent) error {
	wf := e.ensureWF()
	if t.joinGen != wf.joinStartGen {
		if ev == nil || ev.err == nil {
			switch t.stage {
			case joinStartKeyEd:
				t.cleanLevel = max(t.cleanLevel, 1)
			case joinStartKeyX:
				t.cleanLevel = max(t.cleanLevel, 2)
			case joinStartKeyMLKEM:
				t.cleanLevel = max(t.cleanLevel, 3)
			case joinStartKeyEphem:
				t.cleanLevel = max(t.cleanLevel, 4)
			case joinStartSaveCand:
				t.cleanLevel = max(t.cleanLevel, 5)
			case joinStartRPC:
				t.cleanLevel = max(t.cleanLevel, 5)
				if ev != nil {
					var jr v1.JoinPairingResponse
					if proto.Unmarshal(ev.bytes, &jr) == nil && jr.PairingId != "" && jr.CandidateToken != "" {
						e.fireProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_CANCEL_PAIRING, t.server, "", &v1.CancelPairingRequest{
							PairingId: jr.PairingId, CandidateToken: jr.CandidateToken,
						})
					}
				}
			}
		}
		return fatalWfError("canceled", WorkflowReasonPairingCanceled, "")
	}
	if ev != nil && ev.err != nil {
		return ev.err
	}
	switch t.stage {
	case joinStartEntropy:
		tok := e.nextWorkflowToken()
		if !t.existingRepair {
			t.edSlot = "join-ed-" + tok
		}
		t.xSlot, t.mlkemSlot, t.ephemSlot = "join-x-"+tok, "join-mlkem-"+tok, "join-ephem-"+tok
		if !e.readRandom(t.joinerNonce[:]) {
			return ErrNeedEntropy
		}
		if t.existingRepair {
			t.genXAndMLKEM(e, slices.Clone(wf.deviceEdPub))
			return nil
		}
		t.stage = joinStartKeyEd
		e.waitKeyGen(keyCandEd, t.edSlot, true, t, 0)
	case joinStartKeyEd:
		t.genXAndMLKEM(e, ev.bytes)
	case joinStartKeyX:
		t.xPub, t.cleanLevel, t.stage = ev.bytes, 2, joinStartKeyMLKEM
		e.waitKeyGen(keyCandMLKEM, t.mlkemSlot, true, t, 0)
	case joinStartKeyMLKEM:
		if len(ev.bytes) != devicesec.MLKEM768PublicKeySize {
			return devicesec.ErrInvalid
		}
		t.mlkemPub, t.cleanLevel, t.stage = slices.Clone(ev.bytes), 3, joinStartPeek
		e.waitProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_PEEK_PAIRING, t.server, "", &v1.PeekPairingRequest{Code: t.code, ProtocolVersion: e.relayVersion}, t)
	case joinStartPeek:
		var pr v1.PeekPairingResponse
		if proto.Unmarshal(ev.bytes, &pr) != nil || pr.PairingId == "" || len(pr.Commit) != 32 {
			return devicesec.ErrInvalid
		}
		if len(t.commitHint) == 32 && !sameBytes(pr.Commit, t.commitHint) {
			return devicesec.ErrUntrusted
		}
		t.peekResp = &pr
		if pr.PairingVersion == 2 {
			if len(pr.InitiatorPublic) != devicesec.MLKEM768HybridPublicSize || len(pr.Trust) == 0 {
				return devicesec.ErrUntrusted
			}
			pin, approver, err := devicesec.ParsePairTrustDescriptor(pr.Trust)
			if err != nil || !devicesec.IsDeviceID(approver) || (t.existingRepair && wf.record != nil && pin != wf.record.Pin) {
				return devicesec.ErrUntrusted
			}
			t.pairingVersion, t.initPin, t.initApprover, t.ephemSlot = 2, pin, approver, ""
			info := devicesec.PairPQHPKEInfo(
				pr.PairingId, pr.Commit, pr.InitiatorPublic, pr.Trust,
				int32(v1.DeviceKind_DEVICE_KIND_CLIENT), t.edPub, t.xPub, t.mlkemPub,
			)
			t.stage = joinStartEncapPQ
			e.waitEncap([]*corev1.SecurityEncapsulateRecipient{{
				MemberId:    pr.PairingId,
				MlkemPublic: slices.Clone(pr.InitiatorPublic[:devicesec.MLKEM768PublicKeySize]),
				XPublic:     slices.Clone(pr.InitiatorPublic[devicesec.MLKEM768PublicKeySize:]),
				Info:        info,
				ExportLabel: []byte(devicesec.PQPairExportLabel),
			}}, t, 0)
			return nil
		}
		t.pairingVersion = 1
		t.stage = joinStartKeyEphem
		e.waitKeyGen(keyEphemX, t.ephemSlot, false, t, 0)
	case joinStartKeyEphem:
		t.ephemPub, t.cleanLevel = ev.bytes, 4
		return t.saveCandidate(e)
	case joinStartEncapPQ:
		if len(ev.encap) != 1 || ev.encap[0] == nil || len(ev.encap[0].Enc) != devicesec.MLKEM768HybridEncSize || len(ev.encap[0].ExportedKey) != 32 {
			return devicesec.ErrInvalid
		}
		t.joinerKemEnc = slices.Clone(ev.encap[0].Enc)
		t.joinerKemSS = slices.Clone(ev.encap[0].ExportedKey)
		return t.saveCandidate(e)
	case joinStartSaveCand:
		t.cleanLevel, t.stage = 5, joinStartRPC
		req := &v1.JoinPairingRequest{
			Code:                 t.code,
			JoinerKind:           v1.DeviceKind_DEVICE_KIND_CLIENT,
			DevicePublicKey:      slices.Clone(t.edPub),
			DeviceHpkePublicKey:  slices.Clone(t.xPub),
			DeviceMlkemPublicKey: slices.Clone(t.mlkemPub),
			ProtocolVersion:      e.relayVersion,
		}
		if t.pairingVersion == 2 {
			req.JoinerKemEnc = slices.Clone(t.joinerKemEnc)
			req.JoinerNonce = slices.Clone(t.joinerNonce[:])
		} else {
			req.JoinerPublic = slices.Clone(t.ephemPub)
		}
		e.waitProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_JOIN_PAIRING, t.server, "", req, t)
	case joinStartRPC:
		var jr v1.JoinPairingResponse
		if proto.Unmarshal(ev.bytes, &jr) != nil || jr.PairingId == "" || jr.CandidateToken == "" || len(jr.Commit) != 32 {
			return devicesec.ErrInvalid
		}
		if jr.PairingId != t.peekResp.PairingId || !sameBytes(jr.Commit, t.peekResp.Commit) || (len(t.commitHint) == 32 && !sameBytes(jr.Commit, t.commitHint)) {
			return devicesec.ErrUntrusted
		}
		sess := &joinerPairingSession{
			pairingID: jr.PairingId, pairingVersion: t.pairingVersion, server: t.server, code: t.code, commitHint: t.commitHint,
			commit: slices.Clone(jr.Commit), existingRepair: t.existingRepair, replace: t.existingRepair,
			platform: t.platform, description: t.description,
			ephemSlot: t.ephemSlot, ephemPub: slices.Clone(t.ephemPub),
			edSlot: t.edSlot, xSlot: t.xSlot, mlkemSlot: t.mlkemSlot,
			edPublic: slices.Clone(t.edPub), xPublic: slices.Clone(t.xPub), mlkemPublic: slices.Clone(t.mlkemPub),
			reusesDeviceEd: t.existingRepair, candidateToken: jr.CandidateToken,
		}
		if t.pairingVersion == 2 {
			sess.initPub = slices.Clone(t.peekResp.InitiatorPublic)
			sess.initTrustRaw = slices.Clone(t.peekResp.Trust)
			sess.joinerKemEnc = slices.Clone(t.joinerKemEnc)
			sess.joinerKemSS = slices.Clone(t.joinerKemSS)
			sess.joinerNonce = t.joinerNonce
			sess.trust = t.initPin
			sess.approver = t.initApprover
			zeroBytes(t.joinerKemSS)
		}
		wf.joinPairings[jr.PairingId] = sess
		wf.activePoll = &activePoll{kind: PollJoinRevealed, pairingID: jr.PairingId, actionID: t.target.actionID}
		e.pollJoinState(jr.PairingId, v1.PairingState_PAIRING_STATE_REVEALED)
	}
	return nil
}

func (e *Engine) confirmJoinSasAction(actionID uint64, pairingID string) {
	wf := e.ensureWF()
	sess := wf.joinPairings[pairingID]
	if sess == nil || len(sess.pairKey) != 32 || sess.registering {
		e.emitActionResult(actionID, nil, devicesec.ErrStale)
		return
	}
	sess.sasConfirmed = true
	e.clearActivePollWithError(fatalWfError("canceled", WorkflowReasonPairingCanceled, ""))
	wf.activePoll = &activePoll{kind: PollJoinApproved, pairingID: pairingID, actionID: actionID}
	e.pollJoinState(pairingID, v1.PairingState_PAIRING_STATE_APPROVED)
}

type cancelJoinPairingTask struct{ actionID uint64 }

func (t *cancelJoinPairingTask) cancelOnClear(e *Engine, seenActions map[uint64]bool) {
	e.cancelTargetForClear(actionTarget(t.actionID, targetAction), seenActions)
}

func (e *Engine) cancelJoinPairingAction(actionID uint64, pairingID string) {
	wf := e.ensureWF()
	wf.joinStartGen++
	if pairingID == "" && wf.activePoll != nil {
		pairingID = wf.activePoll.pairingID
	}
	if wf.activePoll != nil && (pairingID == "" || wf.activePoll.pairingID == pairingID) {
		e.clearActivePollWithError(fatalWfError("canceled", WorkflowReasonPairingCanceled, ""))
	}
	sess := wf.joinPairings[pairingID]
	delete(wf.joinPairings, pairingID)
	if sess == nil {
		e.emitActionResult(actionID, nil, nil)
		return
	}
	e.discardJoinSessionKeys(sess)
	e.fireDeleteStorage(bktCand, PairingCandidateStorageKey(sess.server, sess.pairingID))
	e.waitProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_CANCEL_PAIRING, sess.server, "", &v1.CancelPairingRequest{
		PairingId: sess.pairingID, CandidateToken: sess.candidateToken,
	}, &cancelJoinPairingTask{actionID: actionID})
}

func (t *cancelJoinPairingTask) step(e *Engine, _ *secEvent) error {
	e.emitActionResult(t.actionID, nil, nil)
	return nil
}

func (e *Engine) cleanupJoinerFailure(sess *joinerPairingSession) {
	wf := e.ensureWF()
	if sess == nil {
		return
	}
	delete(wf.joinPairings, sess.pairingID)
	e.discardJoinSessionKeys(sess)
	e.fireDeleteStorage(bktCand, PairingCandidateStorageKey(sess.server, sess.pairingID))
}

const (
	pollJoinGet uint8 = iota
	pollJoinRevealAgree
	pollJoinMetaEntropy
	pollJoinSendMeta
	pollJoinSignReg
	pollJoinWriteIntent
	pollJoinResumeReg
)

type pollJoinTask struct {
	taskBase
	pairingID, approver, selfID, intentRev string
	want                                   v1.PairingState
	sess                                   *joinerPairingSession
	poll                                   *activePoll
	st                                     *v1.GetPairingResponse
	pin                                    devicesec.Pin
	payload                                *v1.PairingPayload
	regBody                                []byte
	acctPub32                              [32]byte
	newRec                                 *PersistedRecord
	intent                                 *PersistedRegistrationIntent
	signingPhase                           bool
}

func (t *pollJoinTask) clearInFlight() {
	if t.poll != nil {
		t.poll.inFlight = false
	}
}

func (t *pollJoinTask) onError(e *Engine, err error) {
	t.clearInFlight()
	if t.signingPhase {
		t.sess.registering = false
		e.resolveActivePoll(t.pairingID, nil, err)
		return
	}
	e.cleanupJoinerFailure(t.sess)
	e.resolveActivePoll(t.pairingID, nil, err)
}

func (e *Engine) pollJoinState(pairingID string, want v1.PairingState) {
	wf := e.ensureWF()
	sess, poll := wf.joinPairings[pairingID], wf.activePoll
	if sess == nil || poll == nil || poll.pairingID != pairingID {
		e.cancelSecurityPollTimer()
		return
	}
	if poll.inFlight {
		return
	}
	poll.inFlight = true
	e.waitProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING, sess.server, "", &v1.GetPairingRequest{
		PairingId: sess.pairingID, CandidateToken: sess.candidateToken,
	}, &pollJoinTask{pairingID: pairingID, want: want, sess: sess, poll: poll})
}

func (t *pollJoinTask) handleRevealed(e *Engine, st *v1.GetPairingResponse) error {
	wf, sess := e.ensureWF(), t.sess
	if sess.pairingVersion == 2 {
		if len(st.InitiatorNonce) != 32 {
			return devicesec.ErrUntrusted
		}
		var rI [32]byte
		copy(rI[:], st.InitiatorNonce)
		if !sameBytes(devicesec.PairPQCommit(sess.initPub, sess.initTrustRaw, rI), sess.commit) ||
			(len(sess.commitHint) == 32 && !sameBytes(sess.commit, sess.commitHint)) {
			return devicesec.ErrUntrusted
		}
		transcript := devicesec.PairPQTranscript(
			sess.pairingID, sess.commit, sess.initPub, sess.initTrustRaw, sess.joinerKemEnc,
			int32(v1.DeviceKind_DEVICE_KIND_CLIENT), sess.edPublic, sess.xPublic, sess.mlkemPublic,
		)
		ps, err := devicesec.DerivePQPairSecrets(sess.joinerKemSS, transcript, rI, sess.joinerNonce)
		zeroBytes(sess.joinerKemSS)
		sess.joinerKemSS = nil
		if err != nil {
			return err
		}
		sess.pairKey, sess.sasEmoji = slices.Clone(ps.Key), ps.Emoji()
		if sess.platform != "" && sess.description != "" {
			t.stage = pollJoinMetaEntropy
			e.waitEntropy(16, t, 0)
			return nil
		}
		t.clearInFlight()
		e.resolveActivePoll(t.pairingID, &WorkflowResult{Pairing: joinerSessionToProto(sess)}, nil)
		return nil
	}
	if len(st.InitiatorPublic) != 32 || len(st.Trust) == 0 ||
		!sameBytes(devicesec.PairDomainCommit(st.InitiatorPublic, st.Trust), sess.commit) ||
		(len(sess.commitHint) == 32 && !sameBytes(sess.commit, sess.commitHint)) {
		return devicesec.ErrUntrusted
	}
	pin, approver, err := devicesec.ParsePairTrustDescriptor(st.Trust)
	if err != nil || !devicesec.IsDeviceID(approver) || (sess.existingRepair && wf.record != nil && pin != wf.record.Pin) {
		return devicesec.ErrUntrusted
	}
	var initX32 [32]byte
	copy(initX32[:], st.InitiatorPublic)
	t.st, t.pin, t.approver, t.stage = st, pin, approver, pollJoinRevealAgree
	e.waitAgree(keyEphemX, sess.ephemSlot, initX32, false, t, 0)
	return nil
}

func (t *pollJoinTask) handleApproved(e *Engine, st *v1.GetPairingResponse) error {
	wf, sess := e.ensureWF(), t.sess
	if sess.registering {
		return nil
	}
	if st.Payload == nil {
		t.clearInFlight()
		if wf.foreground {
			e.scheduleSecurityPollTimer()
		}
		return nil
	}
	if devicesec.HasUnknownFields(st.Payload) {
		return devicesec.ErrInvalid
	}
	wantVer := uint32(1)
	if sess.pairingVersion == 2 {
		wantVer = 2
	}
	var hdr v1.Header
	if devicesec.UnmarshalKnown(st.Payload.Header, &hdr) != nil || hdr.Version != wantVer || hdr.Kind != v1.PayloadKind_PAYLOAD_KIND_PAIRING || hdr.RequestId != sess.pairingID || hdr.Seq != 0 {
		return devicesec.ErrUntrusted
	}
	plain, err := openPairingEnvelopeAESGCM(sess.pairKey, st.Payload.Nonce, st.Payload.Header, st.Payload.Ciphertext)
	if err != nil {
		return devicesec.ErrUntrusted
	}
	if hdr.Compression == v1.Compression_COMPRESSION_DEFLATE {
		if plain, err = deflateDecompress(plain, maxStoreBlobBytes); err != nil {
			return err
		}
	} else if hdr.Compression != v1.Compression_COMPRESSION_NONE {
		return devicesec.ErrInvalid
	}
	var payload v1.PairingPayload
	if devicesec.UnmarshalKnown(plain, &payload) != nil {
		return devicesec.ErrInvalid
	}
	if pSrv, err := CheckServerURL(payload.Server); err != nil || pSrv != sess.server || len(payload.AccountPublicKey) != 32 ||
		devicesec.ID(payload.AccountPublicKey) != sess.trust.Account {
		return devicesec.ErrUntrusted
	}
	rawStates, rawProofs := make([][]byte, 0, len(payload.SecurityStates)), make([][]byte, 0, len(payload.SecurityStates))
	for _, ss := range payload.SecurityStates {
		if ss == nil || len(ss.State) == 0 {
			return devicesec.ErrInvalid
		}
		rawStates, rawProofs = append(rawStates, ss.State), append(rawProofs, ss.Recovery)
	}
	states, _, _, pqKeys, err := parseAndVerifyChainWithPQ(sess.trust, rawStates, rawProofs)
	if err != nil || len(states) == 0 {
		return devicesec.ErrUntrusted
	}
	head := states[len(states)-1]
	selfID := devicesec.ID(sess.edPublic)
	selfMem, ok := head.Core.Member(selfID)
	if !ok || selfMem.Kind != devicesec.Client || !sameBytes(selfMem.XPublic[:], sess.xPublic) {
		return devicesec.ErrUntrusted
	}
	if head.Core.IsPQ() {
		mh, herr := devicesec.PQPubHashMLKEM768(sess.mlkemPublic)
		if herr != nil || mh != selfMem.MLKemPubHash {
			return devicesec.ErrUntrusted
		}
	}
	var ap *v1.PairApproval
	if head.Core.IsPQ() {
		ap, err = devicesec.VerifyPairApprovalPQ(payload.Approval, payload.ApprovalSignature, payload.ApprovalPqSignature, pqKeys.AuthorityPQPub)
	} else {
		ap, err = VerifyPairApproval(payload.Approval, payload.ApprovalSignature)
	}
	if err != nil ||
		ap.AccountId != sess.trust.Account || ap.PairingId != sess.pairingID || ap.ApproverDeviceId != sess.approver ||
		head.Core.AuthorityID != ap.ApproverDeviceId || ap.CandidateKind != v1.DeviceKind_DEVICE_KIND_CLIENT ||
		!sameBytes(ap.CandidateDevicePublicKey, sess.edPublic) || ap.ReplacesDeviceId != "" {
		return devicesec.ErrUntrusted
	}
	if len(payload.Lease) > 0 {
		if lease, err := devicesec.ParseLease(payload.Lease); err != nil || lease.VerifyPQ(head, pqKeys.AuthorityPQPub) != nil {
			return devicesec.ErrUntrusted
		}
	}
	var floorMs int64
	var priorKeys []ContentKeyEntry
	if sess.existingRepair {
		oldRec := wf.record
		if oldRec == nil || oldRec.Pin != sess.trust || len(rawStates) < len(oldRec.States) {
			return devicesec.ErrStale
		}
		for i, prevRaw := range oldRec.States {
			// For PQ states, grants may be stripped on historical states while State.Hash() stays identical.
			if !sameBytes(rawStates[i], prevRaw) {
				oldSt, oerr := devicesec.ParseState(prevRaw)
				newSt, nerr := devicesec.ParseState(rawStates[i])
				if oerr != nil || nerr != nil {
					return devicesec.ErrStale
				}
				oh, _ := oldSt.Hash()
				nh, _ := newSt.Hash()
				if oh != nh {
					return devicesec.ErrStale
				}
			}
		}
		floorMs, priorKeys = oldRec.FloorMs, slices.Clone(oldRec.ContentKeys)
	}
	floorMs = max(floorMs, e.lastNowMs)
	var acctPub32 [32]byte
	copy(acctPub32[:], payload.AccountPublicKey)
	newRec := &PersistedRecord{
		Pin: sess.trust, MemberID: selfID, Member: true, Server: sess.server, AccountPublicKey: slices.Clone(acctPub32[:]),
		States: rawStates, RecoveryProofs: rawProofs, Lease: slices.Clone(payload.Lease), FloorMs: floorMs, ContentKeys: priorKeys,
		DeviceMLKemPub: slices.Clone(sess.mlkemPublic),
	}
	regBody, err := proto.Marshal((&v1.DeviceRegistration{
		AccountPublicKey: slices.Clone(payload.AccountPublicKey), DevicePublicKey: slices.Clone(sess.edPublic),
		Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, CreatedMs: max(1, e.lastNowMs),
	}))
	if err != nil {
		return err
	}
	signKind, signSlot := keyCandEd, sess.edSlot
	if sess.reusesDeviceEd {
		signKind, signSlot = keyDevEd, ""
	}
	t.payload, t.regBody, t.selfID, t.acctPub32, t.newRec = &payload, regBody, selfID, acctPub32, newRec
	sess.registering, t.signingPhase, t.stage = true, true, pollJoinSignReg
	e.waitSign(signKind, signSlot, append(append([]byte{}, registerContext...), regBody...), t, 0)
	return nil
}

func (t *pollJoinTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil && t.stage != pollJoinGet && t.stage != pollJoinResumeReg && t.stage != pollJoinSendMeta {
		return ev.err
	}
	wf, sess := e.ensureWF(), t.sess
	switch t.stage {
	case pollJoinGet:
		if wf.activePoll == nil || wf.activePoll.pairingID != t.pairingID {
			t.clearInFlight()
			return nil
		}
		if ev.rpcErr != nil {
			if ev.rpcErr.isJoinPairingGone() {
				return fatalWfError("canceled", WorkflowReasonPairingExpiredOrCanceled, "")
			}
			t.clearInFlight()
			if wf.foreground {
				e.scheduleSecurityPollTimer()
			}
			return nil
		} else if ev.err != nil {
			return ev.err
		}
		var st v1.GetPairingResponse
		if proto.Unmarshal(ev.bytes, &st) != nil {
			return devicesec.ErrInvalid
		}
		if st.State == v1.PairingState_PAIRING_STATE_CANCELED {
			return fatalWfError("canceled", WorkflowReasonPairingExpiredOrCanceled, "")
		}
		if st.State < t.want {
			t.clearInFlight()
			if wf.foreground {
				e.scheduleSecurityPollTimer()
			}
			return nil
		}
		if t.want == v1.PairingState_PAIRING_STATE_REVEALED {
			return t.handleRevealed(e, &st)
		}
		return t.handleApproved(e, &st)
	case pollJoinRevealAgree:
		transcript := devicesec.PairDomainTranscript(sess.pairingID, t.st.InitiatorPublic, sess.ephemPub, sess.edPublic, sess.xPublic, int32(v1.DeviceKind_DEVICE_KIND_CLIENT), t.st.Trust)
		ps, err := devicesec.DerivePairSecrets(ev.bytes, transcript)
		if err != nil {
			return err
		}
		if sess.ephemSlot != "" {
			e.reqKeyDiscard(keyEphemX, sess.ephemSlot)
			sess.ephemSlot = ""
		}
		sess.trust, sess.approver, sess.pairKey, sess.sasEmoji = t.pin, t.approver, slices.Clone(ps.Key), ps.Emoji()
		if sess.platform != "" && sess.description != "" {
			t.stage = pollJoinMetaEntropy
			e.waitEntropy(16, t, 0)
			return nil
		}
		t.clearInFlight()
		e.resolveActivePoll(t.pairingID, &WorkflowResult{Pairing: joinerSessionToProto(sess)}, nil)
	case pollJoinMetaEntropy:
		var nonce [12]byte
		if e.readRandom(nonce[:]) {
			if env := sealJoinerMetaEnvelope(sess.pairKey, nonce[:], sess.pairingID, sess.pairingVersion, &v1.DeviceMeta{
				Platform: sess.platform, Description: sess.description,
			}); env != nil {
				t.stage = pollJoinSendMeta
				e.waitProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING, sess.server, "", &v1.GetPairingRequest{
					PairingId: sess.pairingID, CandidateToken: sess.candidateToken, JoinerMeta: env,
				}, t)
				return nil
			}
		}
		t.clearInFlight()
		e.resolveActivePoll(t.pairingID, &WorkflowResult{Pairing: joinerSessionToProto(sess)}, nil)
	case pollJoinSendMeta:
		t.clearInFlight()
		e.resolveActivePoll(t.pairingID, &WorkflowResult{Pairing: joinerSessionToProto(sess)}, nil)
	case pollJoinSignReg:
		regReqBytes, err := proto.Marshal((&v1.RegisterDeviceRequest{
			Registration: t.regBody, Signature: ev.bytes, Approval: slices.Clone(t.payload.Approval),
			ApprovalSignature:   slices.Clone(t.payload.ApprovalSignature),
			ApprovalPqSignature: slices.Clone(t.payload.ApprovalPqSignature),
			DeviceMlkemPublicKey: slices.Clone(sess.mlkemPublic),
			ProtocolVersion:     e.relayVersion,
		}))
		if err != nil {
			return err
		}
		intent := &PersistedRegistrationIntent{
			Server: sess.server, DeviceID: t.selfID, RegisterRequest: regReqBytes, Replace: sess.existingRepair,
			AccountPublicKey: slices.Clone(t.acctPub32[:]), PairingID: sess.pairingID, CandidateToken: sess.candidateToken,
			EdSlot: sess.edSlot, XSlot: sess.xSlot, MLKemSlot: sess.mlkemSlot, MLKemPub: slices.Clone(sess.mlkemPublic),
			ReusesDeviceEd: sess.reusesDeviceEd, Record: t.newRec,
		}
		intentBytes, err := intent.Encode()
		if err != nil {
			return err
		}
		intentRev := e.nextWorkflowToken()
		t.intent, t.intentRev, t.stage = intent, intentRev, pollJoinWriteIntent
		e.writeStorageCAS(bktIntent, "intent", "", intentRev, true, intentBytes, t)
	case pollJoinWriteIntent:
		wf.regIntent, wf.regIntentRev, e.securityLocked, t.stage = t.intent, t.intentRev, true, pollJoinResumeReg
		e.startResumeRegistration(0, parentTarget(t, 0))
	case pollJoinResumeReg:
		sess.registering = false
		t.clearInFlight()
		e.resolveActivePoll(t.pairingID, ev.wfRes, ev.err)
	}
	return nil
}

const (
	resumeRegRPC uint8 = iota
	resumeRegFallbackLogin
	resumeRegCommit
	resumeRegApply
)

type resumeRegistrationTask struct {
	taskBase
	intent *PersistedRegistrationIntent
	regErr *rpcError
	prof   *PersistedPublicProfile
	rev    string
}

func (e *Engine) startResumeRegistration(fgGen uint64, target taskTarget) {
	if fgGen != 0 {
		if err := e.checkFG(fgGen); err != nil {
			e.failTarget(target, err)
			return
		}
	}
	intent := e.ensureWF().regIntent
	if intent == nil || intent.Record == nil {
		e.okTarget(target, nil)
		return
	}
	e.waitRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_REGISTER_DEVICE, intent.Server, "", intent.RegisterRequest, &resumeRegistrationTask{
		taskBase: taskBase{fgGen: fgGen, target: target}, intent: intent,
	}, 0)
}

func (t *resumeRegistrationTask) commitIntent(e *Engine) error {
	wf, intent := e.ensureWF(), t.intent
	if t.fgGen != 0 {
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
	}
	if intent.PairingID != "" && intent.CandidateToken != "" {
		e.fireProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING, intent.Server, "", &v1.GetPairingRequest{
			PairingId: intent.PairingID, CandidateToken: intent.CandidateToken, Received: true,
		})
	}
	var acctPub32 [32]byte
	copy(acctPub32[:], intent.AccountPublicKey)
	prof := &PersistedPublicProfile{Server: intent.Server, Pin: intent.Record.Pin, AccountPublicKey: acctPub32}
	profBytes, err := prof.Encode()
	if err != nil {
		return err
	}
	recBytes, err := intent.Record.Encode()
	if err != nil {
		return err
	}
	rev, expectedRecRev, clearPairKey := e.nextWorkflowToken(), "", ""
	if intent.Replace {
		expectedRecRev = wf.recordRev
	}
	if intent.PairingID != "" {
		clearPairKey = PairingCandidateStorageKey(intent.Server, intent.PairingID)
	}
	batch := buildAccountCommitWrites(intent.Server, intent.Record.Pin, profBytes, recBytes, !intent.Replace || wf.recordRev == "", expectedRecRev, rev, "", false, wf.regIntentRev, clearPairKey)
	var discard []string
	var promoteEd string
	if !intent.ReusesDeviceEd && intent.EdSlot != "" {
		discard, promoteEd = append(discard, intent.EdSlot), intent.EdSlot
	}
	if intent.XSlot != "" {
		discard = append(discard, intent.XSlot)
	}
	if intent.MLKemSlot != "" {
		discard = append(discard, intent.MLKemSlot)
	}
	if intent.MLDSASlot != "" {
		discard = append(discard, intent.MLDSASlot)
	}
	t.prof, t.rev, t.stage = prof, rev, resumeRegCommit
	e.batchCommitStoragePQ(promoteEd, intent.XSlot, intent.MLKemSlot, intent.MLDSASlot, discard, true, batch, t)
	return nil
}

func (t *resumeRegistrationTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil && t.stage != resumeRegRPC && t.stage != resumeRegFallbackLogin {
		return ev.err
	}
	wf, intent := e.ensureWF(), t.intent
	switch t.stage {
	case resumeRegRPC:
		if ev.rpcErr == nil {
			if ev.err != nil {
				return ev.err
			}
			var resp v1.RegisterDeviceResponse
			if proto.Unmarshal(ev.bytes, &resp) != nil || resp.DeviceId != intent.DeviceID {
				return devicesec.ErrUntrusted
			}
			return t.commitIntent(e)
		}
		if ev.rpcErr.isResumeRegFallbackLogin() {
			kind, slot := keyCandEd, intent.EdSlot
			if intent.ReusesDeviceEd {
				kind, slot = keyDevEd, ""
			}
			t.regErr, t.stage = ev.rpcErr, resumeRegFallbackLogin
			e.forceLoginToken(intent.Server, kind, slot, intent.DeviceID, false, 0, false, parentTarget(t, 0))
			return nil
		}
		return ev.rpcErr
	case resumeRegFallbackLogin:
		if ev.err == nil {
			return t.commitIntent(e)
		}
		return t.regErr
	case resumeRegCommit:
		rec := intent.Record.Clone()
		if intent.PairingID != "" {
			delete(wf.joinPairings, intent.PairingID)
		}
		var fallbackEd, fallbackX []byte
		if len(rec.States) > 0 {
			if hd, err := devicesec.ParseState(rec.States[len(rec.States)-1]); err == nil {
				if m, ok := hd.Core.Member(rec.MemberID); ok {
					fallbackEd, fallbackX = m.EdPublic[:], m.XPublic[:]
				}
			}
		}
		e.installCommittedAccount(intent.Server, t.rev, rec, t.prof, ev.storage, fallbackEd, fallbackX)
		t.stage = resumeRegApply
		e.applyPersistedRecordToEngine(rec, parentTarget(t, 0))
	case resumeRegApply:
		rec := wf.record
		if rec != nil && len(rec.States) > 0 {
			if head, pErr := devicesec.ParseState(rec.States[len(rec.States)-1]); pErr == nil {
				e.fireNotifyRecord(rec, head, t.rev)
			}
		}
		e.okTarget(t.target, &WorkflowResult{
			AccountAdopted: &AccountAdopted{
				Server: intent.Server, DeviceId: rec.MemberID, AccountId: rec.Pin.Account, NeedsRecoveryRotation: rec.NeedsRecoveryRotation,
			},
		})
	}
	return nil
}
