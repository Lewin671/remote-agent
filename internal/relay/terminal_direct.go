package relay

import (
	"context"
	"encoding/hex"
	"strings"
	"time"

	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
)

func (lt *liveTerminal) sendDirectControl(typ uint64, body []byte) bool {
	dm := lt.ep.direct.Load()
	if dm == nil || len(body) == 0 {
		return false
	}
	if dp, ok := dm.activePeerFor(lt.ownerPeer); ok && dp.session != nil && dp.peerTerminalDirect.Load() {
		return dp.session.SendControl(typ, body)
	}
	return false
}

func (lt *liveTerminal) sendControlAck(wm linkcore.TermWatermark) {
	_ = lt.sendDirectControl(linkcore.ControlAck, linkcore.EncodeTermAck(linkcore.TermAckMsg{
		Stream:    lt.streamID,
		Direction: linkcore.TermDirToDaemon,
		State:     wm,
	}))
}

func (lt *liveTerminal) sendControlStreamFailed(detail linkcore.TermFrameStatus, state linkcore.TermFlowState) bool {
	return lt.sendDirectControl(linkcore.ControlStreamFailed, linkcore.EncodeStreamFailed(linkcore.StreamFailedMsg{
		Stream:       lt.streamID,
		InputFailure: detail,
		State:        state,
	}))
}

func (c *endpoint) directPeerActive(peerID string) bool {
	dm := c.direct.Load()
	if dm == nil {
		return false
	}
	_, ok := dm.activePeerFor(peerID)
	return ok
}

func (c *endpoint) onDirectPeerPathClosed(peerID string) {
	if c.termHub == nil {
		return
	}
	c.termHub.mu.Lock()
	var list []*liveTerminal
	for _, lt := range c.termHub.live {
		if lt.ownerPeer == peerID {
			list = append(list, lt)
		}
	}
	c.termHub.mu.Unlock()
	nowT := c.termHub.now()
	nowMs := uint64(nowT.UnixMilli())
	for _, lt := range list {
		lt.mu.Lock()
		gen := lt.stream.LegGen("direct")
		hadDirect := gen > 0 || lt.hadDirectLeg
		if gen > 0 {
			lt.stream.CloseLeg("direct", gen)
		}
		// N3: reset directGen when direct leg closes so re-attaching after a new direct session
		// (whose generation restarts at 1) is never silently ignored.
		lt.directGen = 0
		lt.directSession = nil
		rp := lt.relayPath
		relayGen := lt.relayGen
		var replayFrames []linkcore.TermFrame
		var replayFrom, replayTo uint64
		var replayErr error
		var replayOverflow bool
		// B: ONLY replay on streams that attached a direct leg with a Phase 3-capable peer,
		// and ONLY for direct-only frames never written to relay (max(ack, relayWrittenSeq)+1..outSeq).
		// Legacy clients (never declared Phase 3) NEVER receive replay or overflow closes.
		if rp != nil && lt.phase3Eligible && hadDirect {
			floor := lt.stream.ClientOutputAck()
			if lt.relayWrittenSeq > floor {
				floor = lt.relayWrittenSeq
			}
			replayFrom = floor + 1
			replayTo = lt.outSeq
			if replayFrom <= replayTo {
				replayFrames, replayErr = lt.collectReplayFramesLocked(nowMs, replayFrom, replayTo)
				replayOverflow = replayErr != nil
			}
		}
		if !replayOverflow && rp != nil && len(replayFrames) > 0 {
			lt.pendingFallbackReplay = replayFrames
			lt.pendingFallbackGen = relayGen
			lt.startWorkerLocked(func() {
				lt.flushFallbackReplay(rp, relayGen)
			})
		}
		lt.noteLegStateLocked(nowT)
		lt.mu.Unlock()
		if replayOverflow {
			lt.abortReplayOverflow(rp, replayFrom, replayTo, replayErr)
			continue
		}
	}
}

func (c *endpoint) handleDirectTerminalInput(peerID, streamID string, raw []byte) {
	hub := c.terminalHubOwner()
	lt := hub.getLive(streamID)
	if lt == nil || lt.ownerPeer != peerID {
		return
	}
	lt.enqueueInbound(lt.ctx, raw, true)
}

func (c *endpoint) handleDirectTerminalControl(m *directManager, p *directPeer, o peerwire.Opened, now uint64) (uint64, []byte) {
	if !m.peerAuthorized(p) {
		return 0, nil
	}
	peerID := p.binding.Peer.ID
	hub := c.terminalHubOwner()
	receipt := func() (uint64, []byte) {
		return 4, peerwire.AckPayload(o)
	}
	unsupported := func() (uint64, []byte) {
		return linkcore.ControlUnsupported, peerwire.UnsupportedPayload(o)
	}

	switch o.Type {
	case linkcore.ControlAttachPath:
		msg, err := linkcore.DecodeAttachPath(o.Payload)
		if err != nil || msg.Sender != peerID {
			return 0, nil
		}
		lt := hub.getLive(msg.Stream)
		if lt == nil {
			if strings.HasPrefix(msg.LegID, "d:") && p.peerTerminalDirect.Load() {
				// H-B: buffer direct AttachPath arriving slightly ahead of openTerminal for up to 5s.
				nowT := hub.now()
				if hub.storePendingDirect(msg.Stream, pendingDirectAttach{
					peer:      p,
					peerID:    peerID,
					sessionID: msg.Session,
					legID:     msg.LegID,
					gen:       msg.PathGeneration,
					expiresAt: nowT.Add(termPendingDirectTTL),
				}, nowT) {
					return receipt()
				}
			}
			// Explicitly reject unknown-stream AttachPath instead of silently dropping (H-B).
			return unsupported()
		}
		if lt.ownerPeer != peerID || lt.sessionID != msg.Session {
			return unsupported()
		}
		if strings.HasPrefix(msg.LegID, "d:") {
			if !p.peerTerminalDirect.Load() {
				return unsupported()
			}
			lt.mu.Lock()
			if lt.shutdown || lt.closed.Load() || lt.stream.Stopped {
				lt.mu.Unlock()
				return unsupported()
			}
			// If a newer direct session superseded the previous one whose readPath
			// defer was suppressed, detach the stale direct leg before re-attaching.
			if lt.directSession != nil && lt.directSession != p && lt.stream.HasLeg("direct") {
				prevRecovery := lt.stream.NetworkRecovery
				if oldGen := lt.stream.LegGen("direct"); oldGen > 0 {
					lt.stream.CloseLeg("direct", oldGen)
				}
				lt.stream.NetworkRecovery = prevRecovery
				lt.directGen = 0
				lt.directSession = nil
			}
			shouldAttach := !lt.stream.HasLeg("direct") ||
				msg.PathGeneration > lt.directGen ||
				(msg.PathGeneration == lt.directGen && msg.LegID != lt.stream.LegID("direct"))
			if shouldAttach {
				if lt.stream.HasLeg("direct") && msg.PathGeneration <= lt.stream.LegGen("direct") {
					prevRecovery := lt.stream.NetworkRecovery
					if oldGen := lt.stream.LegGen("direct"); oldGen > 0 {
						lt.stream.CloseLeg("direct", oldGen)
					}
					lt.stream.NetworkRecovery = prevRecovery
				}
				if err := lt.stream.AttachLeg("direct", msg.LegID, hub.instance, msg.PathGeneration); err != nil {
					lt.mu.Unlock()
					return unsupported()
				}
				lt.directGen = msg.PathGeneration
				lt.directSession = p
				lt.hadDirectLeg = true
				lt.phase3Eligible = true
				lt.noteLegStateLocked(hub.now())
			}
			lt.mu.Unlock()
			return receipt()
		}
		// Relay leg recovery via AttachPath (N7): 16 raw random bytes in AttachPath.leg_id
		// map to a 32-char lowercase hex /v1/term StreamId matching ordinary streams in length
		// and alphabet, with monotonic PathGeneration and per-stream concurrency cap=1 (M7).
		relayStreamID := hex.EncodeToString([]byte(msg.LegID))
		reqGen := msg.PathGeneration
		clientRendered := msg.State.ToClient.Processed
		lt.mu.Lock()
		if reqGen <= lt.relayAttachGen {
			lt.mu.Unlock()
			return receipt()
		}
		if lt.shutdown || lt.closed.Load() {
			lt.mu.Unlock()
			return 0, nil
		}
		if lt.relayDialInFlight >= 1 {
			lt.relayAttachGen = reqGen
			lt.pendingRelayAttach = &pendingRelayAttach{
				gen:            reqGen,
				streamID:       relayStreamID,
				clientRendered: clientRendered,
			}
			cancelDial := lt.relayDialCancel
			lt.mu.Unlock()
			if cancelDial != nil {
				cancelDial()
			}
			return receipt()
		}
		lt.relayAttachGen = reqGen
		lt.relayDialInFlight = 1
		initial := pendingRelayAttach{
			gen:            reqGen,
			streamID:       relayStreamID,
			clientRendered: clientRendered,
		}
		lt.mu.Unlock()

		if !c.link.Run(func(runCtx context.Context) {
			cur := initial
			finished := false
			defer func() {
				if finished {
					return
				}
				lt.mu.Lock()
				lt.relayDialInFlight = 0
				lt.relayDialCancel = nil
				lt.pendingRelayAttach = nil
				if lt.relayAttachGen > lt.relayGen {
					lt.relayAttachGen = lt.relayGen
				}
				lt.mu.Unlock()
			}()

			for {
				if lt.closed.Load() || lt.ctx.Err() != nil {
					return
				}
				dialCtx, dialCancel := context.WithTimeout(lt.ctx, 20*time.Second)
				lt.mu.Lock()
				if lt.pendingRelayAttach != nil && lt.pendingRelayAttach.gen > cur.gen {
					cur = *lt.pendingRelayAttach
					lt.pendingRelayAttach = nil
					lt.mu.Unlock()
					dialCancel()
					continue
				}
				lt.relayDialCancel = dialCancel
				lt.mu.Unlock()

				if fn := hub.beforeRelayAttachDial.Load(); fn != nil && *fn != nil {
					(*fn)(dialCtx, lt.streamID, cur.gen)
				}
				newPath, err := c.link.Router.OpenStream(dialCtx, transport.StreamRoute{ID: cur.streamID})
				dialCancel()

				lt.mu.Lock()
				lt.relayDialCancel = nil
				if err != nil {
					if lt.pendingRelayAttach != nil {
						cur = *lt.pendingRelayAttach
						lt.pendingRelayAttach = nil
						lt.mu.Unlock()
						continue
					}
					// N5: roll back relayAttachGen if dial failed so a retry at the same or higher gen is accepted.
					if lt.relayAttachGen == cur.gen {
						lt.relayAttachGen = lt.relayGen
					}
					lt.relayDialInFlight = 0
					finished = true
					lt.mu.Unlock()
					return
				}
				if lt.pendingRelayAttach != nil && lt.pendingRelayAttach.gen > cur.gen {
					cur = *lt.pendingRelayAttach
					lt.pendingRelayAttach = nil
					lt.mu.Unlock()
					newPath.Close()
					continue
				}
				lt.mu.Unlock()

				if lt.closed.Load() || lt.ctx.Err() != nil {
					newPath.Close()
					return
				}

				// Hold relayWriteMu across leg install and replay flush so no concurrent
				// sendOutput can write newer seqs onto newPath before replayFrames finish,
				// while keeping lt.mu unlocked across all network I/O.
				lt.relayWriteMu.Lock()
				lt.mu.Lock()
				if lt.shutdown || lt.closed.Load() || lt.ctx.Err() != nil || cur.gen < lt.relayAttachGen || lt.stream.AttachLeg("relay", cur.streamID, hub.instance, cur.gen) != nil {
					lt.mu.Unlock()
					lt.relayWriteMu.Unlock()
					newPath.Close()
				} else {
					oldCancel := lt.relayCancel
					oldPath := lt.relayPath
					lt.relayGen = cur.gen
					lt.relayPath = newPath
					lt.relayLegID = cur.streamID
					lt.pendingFallbackReplay = nil
					lt.pendingFallbackGen = 0
					legCtx, legCancel := context.WithCancel(lt.ctx)
					lt.relayCancel = legCancel
					lt.noteLegStateLocked(hub.now())
					var replayFrames []linkcore.TermFrame
					var replayErr error
					var replayOverflow bool
					replayFrom := cur.clientRendered + 1
					replayTo := lt.outSeq
					if cur.clientRendered < lt.outSeq {
						lt.relayWrittenSeq = cur.clientRendered
						replayFrames, replayErr = lt.collectReplayFramesLocked(uint64(hub.now().UnixMilli()), replayFrom, replayTo)
						replayOverflow = replayErr != nil
						if replayOverflow {
							lt.explicitClosed = true
							lt.relayWrittenSeq = lt.outSeq
						}
					} else {
						lt.relayWrittenSeq = lt.outSeq
					}
					lt.mu.Unlock()

					if oldCancel != nil {
						oldCancel()
					}
					if oldPath != nil {
						oldPath.Close()
					}
					if replayOverflow {
						lt.relayWriteMu.Unlock()
						lt.abortReplayOverflow(newPath, replayFrom, replayTo, replayErr)
						return
					}

					var replayWriteErr error
					for _, f := range replayFrames {
						if lt.closed.Load() || legCtx.Err() != nil {
							replayWriteErr = context.Canceled
							break
						}
						wctx, wcancel := context.WithTimeout(legCtx, 10*time.Second)
						werr := newPath.Write(wctx, f.RawEnvelope)
						wcancel()
						if werr != nil {
							replayWriteErr = werr
							break
						}
						lt.mu.Lock()
						if lt.relayPath == newPath && lt.relayGen == cur.gen {
							lt.noteRelayWrittenLocked(f.Seq)
						}
						lt.mu.Unlock()
					}
					if replayWriteErr != nil {
						shouldCancel := lt.detachRelayLeg(newPath, cur.gen)
						lt.relayWriteMu.Unlock()
						legCancel()
						newPath.Close()
						if shouldCancel {
							lt.cancel()
						}
					} else {
						lt.mu.Lock()
						started := false
						if lt.relayPath == newPath && lt.relayGen == cur.gen {
							started = lt.startWorkerLocked(func() {
								lt.readRelayLeg(legCtx, newPath, cur.gen)
							})
						}
						lt.mu.Unlock()
						lt.relayWriteMu.Unlock()
						if !started {
							legCancel()
							newPath.Close()
						}
					}
				}

				lt.mu.Lock()
				if lt.pendingRelayAttach != nil && !lt.shutdown && !lt.closed.Load() && lt.ctx.Err() == nil {
					cur = *lt.pendingRelayAttach
					lt.pendingRelayAttach = nil
					lt.mu.Unlock()
					continue
				}
				if lt.relayAttachGen > lt.relayGen {
					lt.relayAttachGen = lt.relayGen
				}
				lt.pendingRelayAttach = nil
				lt.relayDialInFlight = 0
				finished = true
				lt.mu.Unlock()
				return
			}
		}) {
			lt.mu.Lock()
			lt.relayDialInFlight = 0
			lt.relayDialCancel = nil
			lt.pendingRelayAttach = nil
			if lt.relayAttachGen > lt.relayGen {
				lt.relayAttachGen = lt.relayGen
			}
			lt.mu.Unlock()
			return 0, nil
		}
		return receipt()

	case linkcore.ControlInputStatus:
		msg, err := linkcore.DecodeInputStatus(o.Payload)
		if err != nil {
			return 0, nil
		}
		lt, ts := hub.getQueryable(msg.Stream, now)
		// A: retired/stopped streams are no longer attachable or accepting inputs;
		// report Available=false so the client enters confirmation/rebuild instead of Live.
		if lt == nil || lt.closed.Load() || ts == nil || ts.PeerID != peerID || ts.Stopped {
			return linkcore.ControlInputStatusReply, linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
				Stream:    msg.Stream,
				QueryID:   msg.QueryID,
				Available: false,
				Complete:  true,
			})
		}
		var snap linkcore.TermStatusSnapshot
		if len(msg.SnapshotToken) > 0 {
			tokKey := snapshotCacheKey(msg.Stream, msg.SnapshotToken)
			cached, ok := hub.loadSnapshot(tokKey, msg.Stream, peerID, now)
			if !ok || !linkcore.VerifySnapshotToken(cached.State, msg.SnapshotToken) {
				return linkcore.ControlInputStatusReply, linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
					Stream:    msg.Stream,
					QueryID:   msg.QueryID,
					Available: false,
					Complete:  true,
				})
			}
			snap = cached
		} else {
			var ready bool
			lt.mu.Lock()
			snap, ready = ts.QueryStatusPaged(now, hex.EncodeToString(msg.QueryID), msg.FromSeq, msg.Limit, o.Context.Deadline)
			lt.mu.Unlock()
			if !ready {
				return receipt()
			}
			hub.storeSnapshot(snapshotCacheKey(msg.Stream, snap.Token[:]), msg.Stream, peerID, snap, now)
		}
		page := buildInputStatusReplyPage(msg.Stream, msg.QueryID, snap, msg.FromSeq, int(msg.Limit))
		return linkcore.ControlInputStatusReply, linkcore.EncodeInputStatusReply(page)

	case linkcore.ControlAck:
		ack, isStreamAck, err := linkcore.DecodeTermAck(o.Payload)
		if err != nil || !isStreamAck {
			return 0, nil
		}
		lt := hub.getLive(ack.Stream)
		if lt == nil || lt.ownerPeer != peerID {
			return 0, nil
		}
		lt.mu.Lock()
		if ack.Direction == linkcore.TermDirToClient {
			lt.stream.NoteClientOutputAck(ack.State.Processed)
		} else {
			lt.stream.PruneConfirmedDetails(ack.State.Processed)
		}
		lt.mu.Unlock()
		return 0, nil

	case linkcore.ControlReplay:
		msg, err := linkcore.DecodeReplay(o.Payload)
		if err != nil || msg.Direction != linkcore.TermDirToClient {
			return 0, nil
		}
		lt := hub.getLive(msg.Stream)
		if lt == nil || lt.ownerPeer != peerID {
			return 0, nil
		}
		lt.mu.Lock()
		if msg.FromSeq > lt.outSeq {
			lt.mu.Unlock()
			return receipt()
		}
		targetSeq := msg.ThroughSeq
		if targetSeq == 0 || targetSeq > lt.outSeq {
			targetSeq = lt.outSeq
		}
		maxBytes := msg.MaxBytes
		if maxBytes == 0 || maxBytes > linkcore.TermOutputReplayMaxBytes {
			maxBytes = linkcore.TermOutputReplayMaxBytes
		}
		maxFrames := msg.MaxFrames
		if maxFrames == 0 || maxFrames > linkcore.TermOutputReplayMaxFrames {
			maxFrames = linkcore.TermOutputReplayMaxFrames
		}
		frames, rerr := lt.stream.ReplayOutput(uint64(hub.now().UnixMilli()), msg.FromSeq, targetSeq, maxBytes, maxFrames)
		rp := lt.relayPath
		lt.mu.Unlock()
		// D: Normal paginated Replay stopping cleanly at maxFrames/maxBytes is NOT overflow;
		// only abort when the replay window genuinely missed msg.FromSeq or errored.
		if replayPageMissing(frames, msg.FromSeq, rerr) {
			lt.abortReplayOverflow(rp, msg.FromSeq, targetSeq, rerr)
			return receipt()
		}
		for _, f := range frames {
			if !m.peerAuthorized(p) {
				break
			}
			_ = p.enqueueTerm(f.RawEnvelope, hub.now().Add(10*time.Second))
		}
		return receipt()

	case linkcore.ControlBarrier:
		msg, err := linkcore.DecodeBarrier(o.Payload)
		if err != nil {
			return 0, nil
		}
		lt, ts := hub.getQueryable(msg.Stream, now)
		if ts == nil || ts.PeerID != peerID {
			return linkcore.ControlBarrierReply, linkcore.EncodeBarrierReply(linkcore.BarrierReplyMsg{
				Stream:    msg.Stream,
				BarrierID: msg.BarrierID,
				Final:     false,
				Accepted:  false,
			})
		}
		var snap linkcore.TermStatusSnapshot
		var ready bool
		if lt != nil {
			lt.mu.Lock()
			snap, ready = ts.RequestBarrier(now, hex.EncodeToString(msg.BarrierID), msg.StopAdmission)
			if ready && msg.StopAdmission {
				lt.explicitClosed = true
			}
			lt.mu.Unlock()
		} else {
			snap = ts.FreezeSnapshot(now, true)
			ready = true
		}
		if !ready {
			return receipt()
		}
		replyBody := linkcore.EncodeBarrierReply(linkcore.BarrierReplyMsg{
			Stream:    msg.Stream,
			BarrierID: msg.BarrierID,
			State:     snap.State,
			Final:     snap.Final,
			Accepted:  true,
		})
		if lt != nil && msg.StopAdmission {
			lt.cancel()
		}
		return linkcore.ControlBarrierReply, replyBody

	case linkcore.ControlClosePath:
		msg, err := linkcore.DecodeClosePath(o.Payload)
		if err != nil {
			return 0, nil
		}
		lt := hub.getLive(msg.Stream)
		if lt == nil || lt.ownerPeer != peerID {
			return receipt()
		}
		nowT := hub.now()
		lt.mu.Lock()
		if strings.HasPrefix(msg.LegID, "d:") {
			if lt.stream.LegID("direct") == msg.LegID && lt.stream.LegGen("direct") == msg.PathGeneration {
				lt.stream.CloseLeg("direct", msg.PathGeneration)
				if !lt.stream.HasLeg("direct") {
					lt.directGen = 0
					lt.directSession = nil
				}
			}
			if msg.Reason == 1 {
				lt.explicitClosed = true
			}
			lt.noteLegStateLocked(nowT)
			cancelNow := msg.Reason == 1
			lt.mu.Unlock()
			if cancelNow {
				lt.cancel()
			}
			return receipt()
		}
		if lt.relayLegID == msg.LegID || lt.relayLegID == hex.EncodeToString([]byte(msg.LegID)) {
			rc := lt.relayCancel
			rp := lt.relayPath
			lt.relayPath = nil
			lt.relayCancel = nil
			lt.pendingFallbackReplay = nil
			lt.pendingFallbackGen = 0
			lt.stream.CloseLeg("relay", lt.relayGen)
			if msg.Reason == 1 {
				lt.explicitClosed = true
			}
			lt.noteLegStateLocked(nowT)
			cancelNow := msg.Reason == 1 || !lt.phase3Eligible
			lt.mu.Unlock()
			if rc != nil {
				rc()
			}
			if rp != nil {
				rp.Close()
			}
			if cancelNow {
				lt.cancel()
			}
			return receipt()
		}
		lt.mu.Unlock()
		return receipt()
	}
	return 0, nil
}
