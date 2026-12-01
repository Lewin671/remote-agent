package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func buildRich1200Events(sid string) ([]*v1.Event, *v1.SessionHistorySnapshot) {
	red := projection.NewReducer(v1.Agent_AGENT_CLAUDE)
	events := make([]*v1.Event, 0, 1200)
	var snap1000 *v1.SessionHistorySnapshot

	for seq := uint64(1); seq <= 1200; seq++ {
		ts := &timestamppb.Timestamp{Seconds: 1_790_000_000 + int64(seq)}
		ev := &v1.Event{
			SessionId: sid,
			Seq:       seq,
			Time:      ts,
		}
		switch seq {
		case 1:
			ev.Kind = &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "initial parent prompt"}}
		case 2:
			ev.Kind = &v1.Event_SessionForked{SessionForked: &v1.SessionForked{
				SourceSessionId: "parent-sess-1",
				SourceTitle:     "Pre-K Forked Title",
			}}
		case 695:
			// Cross-window ToolStarted (< 701) paired with ToolCall at 705 (>= 701)!
			ev.Kind = &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{
				CallId:   "cross-window-tool",
				Kind:     v1.ToolKind_TOOL_KIND_COMMAND,
				ItemType: "Bash",
				Title:    "cross-window build",
			}}
		case 705:
			ev.Kind = &v1.Event_ToolCall{ToolCall: &v1.ToolCall{
				CallId:   "cross-window-tool",
				Kind:     v1.ToolKind_TOOL_KIND_COMMAND,
				ItemType: "Bash",
				Title:    "cross-window build",
				Status:   "completed",
			}}
		case 995:
			ev.Kind = &v1.Event_TokenUsage{TokenUsage: &v1.TokenUsage{
				InputTokens:     50_000,
				OutputTokens:    8_000,
				LastTotalTokens: 58_000,
				ContextWindow:   200_000,
			}}
		case 998:
			ev.Kind = &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
				ApprovalId: "ap-pre-k",
				ToolName:   "Bash",
				Command:    "ls -la",
			}}
		case 999:
			ev.Kind = &v1.Event_ApprovalResolved{ApprovalResolved: &v1.ApprovalResolved{
				ApprovalId: "ap-pre-k",
				Decision:   v1.ApprovalDecision_APPROVAL_DECISION_ALLOW,
			}}
		case 1005:
			ev.Kind = &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}
		case 1010:
			ev.Kind = &v1.Event_TokenUsage{TokenUsage: &v1.TokenUsage{
				InputTokens:     54_000,
				OutputTokens:    9_500,
				LastTotalTokens: 63_500,
				ContextWindow:   200_000,
			}}
		case 1012:
			ev.Kind = &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{
				Outcome:    v1.TurnOutcome_TURN_OUTCOME_COMPLETED,
				DurationMs: 2500,
			}}
		case 1185:
			ev.Kind = &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}
		case 1188:
			ev.Kind = &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{
				CallId: "plan-1188",
				Text:   "## Anchored Plan\n1. Verify snapshot",
			}}
		case 1190:
			ev.Kind = &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
				ApprovalId: "ap-live-1190",
				ToolName:   "Bash",
				Command:    "go test ./...",
			}}
		default:
			if seq%25 == 0 && seq < 1180 {
				ev.Kind = &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: fmt.Sprintf("user turn %d", seq)}}
			} else {
				ev.Kind = &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: fmt.Sprintf("agent msg %d", seq)}}
			}
		}
		events = append(events, ev)
		red.Append([]*v1.Event{ev})
		if seq == 1000 {
			snap1000 = red.ExportSnapshot(1000)
		}
	}
	return events, snap1000
}

func findGetEventsRpcs(effs []*corev1.Effect) []struct {
	opID uint64
	req  *v1.GetEventsRequest
} {
	var out []struct {
		opID uint64
		req  *v1.GetEventsRequest
	}
	for _, eff := range effs {
		r := eff.GetTransport().GetRelayRpc()
		if r == nil || r.Method != corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_EVENTS {
			continue
		}
		var req v1.GetEventsRequest
		if err := proto.Unmarshal(r.RequestBytes, &req); err == nil {
			out = append(out, struct {
				opID uint64
				req  *v1.GetEventsRequest
			}{opID: r.OpId, req: &req})
		}
	}
	return out
}

func findCacheReadEvents(effs []*corev1.Effect) []*corev1.CacheReadEvents {
	var out []*corev1.CacheReadEvents
	for _, eff := range effs {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			out = append(out, cr)
		}
	}
	return out
}

func findCacheWriteEvents(effs []*corev1.Effect) []*corev1.CacheWriteStoredEvents {
	var out []*corev1.CacheWriteStoredEvents
	for _, eff := range effs {
		if cw := eff.GetStorage().GetCacheWrite().GetWriteStoredEvents(); cw != nil {
			out = append(out, cw)
		}
	}
	return out
}

func TestColdOpenSnapshotBandwidthLiveAppendWarmCacheAndUpwardPagination(t *testing.T) {
	const sid = "sess-long-1200"
	events, snap1000 := buildRich1200Events(sid)

	fx := bootConnectedCore(t, 10_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		// Machine is OFFLINE during cold open!
		m := r.MachineWire(r.M1, false, 9_500, &v1.MachineMeta{
			Hostname:        "OfflineMac",
			ProtocolVersion: sync.PeerVersion,
			Capabilities:    &v1.MachineCapabilities{SessionSnapshots: true},
		})
		s := r.SessionWire(sid, r.M1, 1200, 9_500, 0, &v1.Session{
			Id:         sid,
			Cwd:        "/work/repo",
			Agent:      v1.Agent_AGENT_CLAUDE,
			Status:     v1.SessionStatus_SESSION_STATUS_RUNNING,
			ForkedFrom: "parent-sess-1",
		}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
	})
	c := fx.core
	r := fx.relay

	wireEvents := make([]*v1.StoredEvent, len(events))
	for i, ev := range events {
		wireEvents[i] = r.StoredEventWire(sid, ev.Seq, ev)
	}
	snapEnv1000 := r.SessionSnapshotWire(sid, snap1000)

	// 1. Cold-open watch with empty local cache while machine is offline.
	watchBatch := c.Dispatch(&corev1.Event{
		NowMs:  10_100,
		MonoMs: 10_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	cacheReads := findCacheReadEvents(watchBatch.Effects)
	if len(cacheReads) != 1 || !cacheReads[0].Newest || !cacheReads[0].IncludeSnapshot {
		t.Fatalf("expected initial CacheReadEvents(newest=true, include_snapshot=true), got %+v", cacheReads)
	}

	// Deliver empty local cache -> triggers cold-open tail GetEvents with include_snapshot=true.
	missBatch := c.Dispatch(&corev1.Event{
		NowMs:  10_110,
		MonoMs: 10_110,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      cacheReads[0].OpId,
				SessionId: sid,
			},
		}}},
	})
	rpcs := findGetEventsRpcs(missBatch.Effects)
	if len(rpcs) != 1 {
		t.Fatalf("expected exactly 1 cold-open GetEvents RPC, got %d", len(rpcs))
	}
	if rpcs[0].req.AfterSeq != 700 || rpcs[0].req.Limit != 500 || !rpcs[0].req.IncludeSnapshot {
		t.Fatalf("unexpected cold-open GetEvents request: %+v", rpcs[0].req)
	}

	// Deliver tail [701..1200] + snapshot(through_seq=1000).
	tailResp := testrelay.MarshalStd(&v1.GetEventsResponse{
		Events:          wireEvents[700:1200],
		SessionSnapshot: snapEnv1000,
		HasEarlier:      true,
	})
	tailBatch := c.Dispatch(&corev1.Event{
		NowMs:  10_120,
		MonoMs: 10_120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          rpcs[0].opID,
				ResponseBytes: tailResp,
			},
		}}},
	})
	// r.Pump returns tailBatch.Effects plus any async security batch completions.
	allTailEffs := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 10_125, tailBatch.Effects)

	// CRITICAL ASSERTION: ZERO follow-up GetEvents RPCs (no background backfill from seq=1)!
	if followRpcs := findGetEventsRpcs(allTailEffs); len(followRpcs) != 0 {
		t.Fatalf("expected 0 follow-up GetEvents RPCs after anchoring on snapshot, got %+v", followRpcs)
	}

	// Verify both tail events and raw_snapshot were persisted to local cache!
	writes := findCacheWriteEvents(allTailEffs)
	var persistedSnapshot []byte
	var persistedEvents int
	for _, w := range writes {
		persistedEvents += len(w.RawEvents)
		if len(w.RawSnapshot) > 0 {
			persistedSnapshot = w.RawSnapshot
		}
	}
	if persistedEvents != 500 || len(persistedSnapshot) == 0 {
		t.Fatalf("expected 500 cached tail events and non-empty raw_snapshot, got events=%d snapBytes=%d", persistedEvents, len(persistedSnapshot))
	}

	// Verify accurate projected SessionViewModel while daemon is offline!
	vmResp, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{
		Session: &corev1.SessionScreenRequest{
			SessionId: sid,
			Window:    &corev1.SessionWindowRequest{Limit: 600},
		},
	}})
	if err != nil {
		t.Fatalf("View(session): %v", err)
	}
	vm := vmResp.GetSession()
	if !vm.GetHasEarlierMessages() || vm.GetLoadingEarlierMessages() {
		t.Fatalf("expected HasEarlierMessages=true, LoadingEarlierMessages=false, got has=%v loading=%v", vm.GetHasEarlierMessages(), vm.GetLoadingEarlierMessages())
	}
	if vm.GetTimeline().GetHasGap() || vm.GetTimeline().GetBackfilling() || !vm.GetTimeline().GetLoaded() {
		t.Fatalf("expected anchored timeline (hasGap=false, backfilling=false, loaded=true), got %+v", vm.GetTimeline())
	}
	if vm.GetHeader().GetForkedFromTitle().GetLiteral() != "Pre-K Forked Title" {
		t.Fatalf("expected pre-K fork source title preserved in header, got %+v", vm.GetHeader().GetForkedFromTitle())
	}
	if !vm.GetDock().GetHasItem() || vm.GetDock().GetApproval().GetApprovalId() != "ap-live-1190" {
		t.Fatalf("expected pending approval ap-live-1190 in dock, got %+v", vm.GetDock())
	}
	var sawCrossWindowTool bool
	for _, it := range vm.GetTimeline().GetItems() {
		if tc := it.GetToolCall(); tc != nil && strings.Contains(tc.GetTitle(), "cross-window build") {
			sawCrossWindowTool = true
		}
	}
	if !sawCrossWindowTool {
		t.Fatal("expected cross-window ToolCall (started at 695 < 701, completed at 705) to render in timeline")
	}

	// 2. Live StreamEvent append at seq=1201 must append immediately even though windowStartSeq=701 > 1!
	ev1201 := r.StoredEventWire(sid, 1201, &v1.Event{
		SessionId: sid,
		Seq:       1201,
		Time:      &timestamppb.Timestamp{Seconds: 1_790_001_201},
		Kind:      &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "live stream event 1201"}},
	})
	liveFrame := testrelay.MarshalStd(&v1.ServerFrame{
		Kind: &v1.ServerFrame_EventsAppended{
			EventsAppended: &v1.EventsAppended{
				MachineId: r.M1,
				SessionId: sid,
				Events:    []*v1.StoredEvent{ev1201},
			},
		},
	})
	liveBatch := c.Dispatch(&corev1.Event{
		NowMs:  10_200,
		MonoMs: 10_200,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: fx.legID, RawServerFrame: liveFrame},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 10_205, liveBatch.Effects)

	vmAfterLive, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{
		Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 20}},
	}})
	itemsLive := vmAfterLive.GetSession().GetTimeline().GetItems()
	if len(itemsLive) == 0 || !strings.Contains(itemsLive[len(itemsLive)-1].GetAgentMessage().GetMarkdown(), "live stream event 1201") {
		t.Fatalf("expected live stream event 1201 appended immediately on anchored session, got last=%+v", itemsLive[len(itemsLive)-1])
	}

	// 3. On-demand upward pagination ("Load earlier messages") across 4 steps:
	//    - Step 1 ([501..700]): cache miss -> Relay GetEvents(before_seq=701, limit=200)
	//    - Step 2 ([301..500]): local cache hit -> ZERO Relay RPC!
	//    - Step 3 ([101..300]): cache miss -> Relay GetEvents(before_seq=301, limit=200)
	//    - Step 4 ([1..100]):   cache miss -> Relay GetEvents(before_seq=101, limit=200) -> HasEarlierMessages=false!

	// Step 1: Relay [501..700]
	step1 := c.Dispatch(&corev1.Event{
		NowMs:  10_300,
		MonoMs: 10_300,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	cr1 := findCacheReadEvents(step1.Effects)
	if len(cr1) != 1 || cr1[0].BeforeSeq != 701 || cr1[0].Limit != 200 {
		t.Fatalf("step 1 expected CacheReadEvents(before_seq=701, limit=200), got %+v", cr1)
	}
	vmLoading, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
	if !vmLoading.GetSession().GetLoadingEarlierMessages() {
		t.Fatal("expected LoadingEarlierMessages=true while pagination is in flight")
	}
	step1Miss := c.Dispatch(&corev1.Event{
		NowMs:  10_305,
		MonoMs: 10_305,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr1[0].OpId, SessionId: sid},
		}}},
	})
	rpc1 := findGetEventsRpcs(step1Miss.Effects)
	if len(rpc1) != 1 || rpc1[0].req.BeforeSeq != 701 || rpc1[0].req.Limit != 200 {
		t.Fatalf("step 1 expected Relay GetEvents(before_seq=701, limit=200), got %+v", rpc1)
	}
	step1Done := c.Dispatch(&corev1.Event{
		NowMs:  10_310,
		MonoMs: 10_310,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: rpc1[0].opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:     wireEvents[500:700],
					HasEarlier: true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 10_312, step1Done.Effects)
	vm1, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 1000}}}})
	if !vm1.GetSession().GetHasEarlierMessages() || vm1.GetSession().GetLoadingEarlierMessages() || vm1.GetSession().GetTimeline().GetWindowFirstSeq() != 501 {
		t.Fatalf("after step 1 expected firstSeq=501 hasEarlier=true loading=false, got firstSeq=%d has=%v loading=%v",
			vm1.GetSession().GetTimeline().GetWindowFirstSeq(), vm1.GetSession().GetHasEarlierMessages(), vm1.GetSession().GetLoadingEarlierMessages())
	}

	// Step 2: Local cache hit [301..500] -> zero Relay RPC!
	step2 := c.Dispatch(&corev1.Event{
		NowMs:  10_320,
		MonoMs: 10_320,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	cr2 := findCacheReadEvents(step2.Effects)
	if len(cr2) != 1 || cr2[0].BeforeSeq != 501 {
		t.Fatalf("step 2 expected CacheReadEvents(before_seq=501), got %+v", cr2)
	}
	rawCached301To500 := make([][]byte, 0, 200)
	for _, se := range wireEvents[300:500] {
		rawCached301To500 = append(rawCached301To500, testrelay.MarshalStd(se))
	}
	step2Hit := c.Dispatch(&corev1.Event{
		NowMs:  10_325,
		MonoMs: 10_325,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      cr2[0].OpId,
				SessionId: sid,
				RawEvents: rawCached301To500,
			},
		}}},
	})
	step2All := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 10_326, step2Hit.Effects)
	if rpcs2 := findGetEventsRpcs(step2All); len(rpcs2) != 0 {
		t.Fatalf("step 2 expected 0 Relay RPCs when cache held full 200-event contiguous page, got %+v", rpcs2)
	}

	// Steps 3 & 4: [101..300] and [1..100] down to seq=1.
	for _, step := range []struct {
		before uint64
		slice  []*v1.StoredEvent
		more   bool
	}{
		{before: 301, slice: wireEvents[100:300], more: true},
		{before: 101, slice: wireEvents[0:100], more: false},
	} {
		sb := c.Dispatch(&corev1.Event{
			NowMs:  10_350,
			MonoMs: 10_350,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
				SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
			}}},
		})
		crs := findCacheReadEvents(sb.Effects)
		if len(crs) != 1 || crs[0].BeforeSeq != step.before {
			t.Fatalf("expected CacheReadEvents(before=%d), got %+v", step.before, crs)
		}
		mb := c.Dispatch(&corev1.Event{
			NowMs:  10_355,
			MonoMs: 10_355,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
				CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: crs[0].OpId, SessionId: sid},
			}}},
		})
		gr := findGetEventsRpcs(mb.Effects)
		if len(gr) != 1 || gr[0].req.BeforeSeq != int64(step.before) {
			t.Fatalf("expected Relay GetEvents(before=%d), got %+v", step.before, gr)
		}
		db := c.Dispatch(&corev1.Event{
			NowMs:  10_360,
			MonoMs: 10_360,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId: gr[0].opID,
					ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
						Events:     step.slice,
						HasEarlier: step.more,
					}),
				},
			}}},
		})
		r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 10_362, db.Effects)
	}

	vmFull, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{
		Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 2000}},
	}})
	if vmFull.GetSession().GetHasEarlierMessages() || vmFull.GetSession().GetLoadingEarlierMessages() {
		t.Fatalf("expected HasEarlierMessages=false at seq=1, got has=%v loading=%v", vmFull.GetSession().GetHasEarlierMessages(), vmFull.GetSession().GetLoadingEarlierMessages())
	}
	if vmFull.GetSession().GetTimeline().GetWindowFirstSeq() != 1 {
		t.Fatalf("expected WindowFirstSeq=1 after full upward pagination, got %d", vmFull.GetSession().GetTimeline().GetWindowFirstSeq())
	}

	// 4. Warm Open from Local Snapshot Cache:
	//    Fresh Core opens sid (ServerLastSeq=1200) with newest 128 cached events [1073..1200] + persistedSnapshot(1000) -> Wait:
	//    1000 < 1072, so test BOTH:
	//    (a) snapshot(1100) >= 1072 -> ZERO network fetches at all!
	red1100 := projection.NewReducer(v1.Agent_AGENT_CLAUDE)
	red1100.Append(events[:1100])
	snap1100Raw := testrelay.MarshalStd(r.SessionSnapshotWire(sid, red1100.ExportSnapshot(1100)))
	newest128 := make([][]byte, 0, 128)
	for _, se := range wireEvents[1072:1200] {
		newest128 = append(newest128, testrelay.MarshalStd(se))
	}

	fxWarm := bootConnectedCore(t, 20_000, func(rw *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		m := r.MachineWire(r.M1, false, 19_500, &v1.MachineMeta{Hostname: "OfflineMac", ProtocolVersion: sync.PeerVersion})
		s := r.SessionWire(sid, r.M1, 1200, 19_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
	})
	// Align fxWarm security with r by using fxWarm's own fixture to seal warm data:
	warmWireEvents := make([][]byte, 0, 128)
	for _, ev := range events[1072:1200] {
		warmWireEvents = append(warmWireEvents, testrelay.MarshalStd(fxWarm.relay.StoredEventWire(sid, ev.Seq, ev)))
	}
	warmSnap1100Raw := testrelay.MarshalStd(fxWarm.relay.SessionSnapshotWire(sid, red1100.ExportSnapshot(1100)))
	_ = snap1100Raw
	_ = newest128
	// Re-deliver session under fxWarm's own fixture keys:
	warmStream := fxWarm.core.Dispatch(&corev1.Event{
		NowMs: 20_050, MonoMs: 20_050,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: fxWarm.legID, ServerTimeMs: 20_050},
		}}},
	})
	warmOps := testrelay.FindRefreshOps(warmStream.Effects)
	deliverAppRefresh(fxWarm.core, 20_060, warmOps,
		[]*v1.Machine{fxWarm.relay.MachineWire(fxWarm.relay.M1, false, 19_500, &v1.MachineMeta{Hostname: "OfflineMac", ProtocolVersion: sync.PeerVersion})},
		[]*v1.RemoteSession{fxWarm.relay.SessionWire(sid, fxWarm.relay.M1, 1200, 19_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)},
		nil, nil,
	)

	wBatch := fxWarm.core.Dispatch(&corev1.Event{
		NowMs: 20_100, MonoMs: 20_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	wReads := findCacheReadEvents(wBatch.Effects)
	if len(wReads) != 1 || !wReads[0].Newest || !wReads[0].IncludeSnapshot {
		t.Fatalf("warm watch expected CacheReadEvents(newest=true, include_snapshot=true), got %+v", wReads)
	}
	wLoaded := fxWarm.core.Dispatch(&corev1.Event{
		NowMs: 20_110, MonoMs: 20_110,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:        wReads[0].OpId,
				SessionId:   sid,
				RawEvents:   warmWireEvents,
				RawSnapshot: warmSnap1100Raw,
			},
		}}},
	})
	wAll := fxWarm.relay.Pump(func(ev *corev1.Event) []*corev1.Effect { return fxWarm.core.Dispatch(ev).GetEffects() }, 20_115, wLoaded.Effects)
	if len(findCacheReadEvents(wAll)) != 0 {
		t.Fatalf("expected 0 follow-up CacheReadEvents pages on warm snapshot anchor, got %+v", findCacheReadEvents(wAll))
	}
	for _, g := range findGetEventsRpcs(wAll) {
		if g.req.AfterSeq < 1200 || g.req.BeforeSeq != 0 {
			t.Fatalf("expected zero network backfill below 1200 on warm snapshot anchor, got %+v", g.req)
		}
	}
	vmWarm, _ := fxWarm.core.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 200}}}})
	if !vmWarm.GetSession().GetHasEarlierMessages() || !vmWarm.GetSession().GetDock().GetHasItem() {
		t.Fatalf("warm open expected anchored view with HasEarlierMessages=true and pending approval dock, got %+v", vmWarm.GetSession())
	}
}

func TestSessionSnapshotTamperAndReplayRejection(t *testing.T) {
	const sid = "sess-tamper-1200"
	events, snap1000 := buildRich1200Events(sid)

	for _, tc := range []struct {
		name   string
		mutate func(r *testrelay.Fixture) *v1.Envelope
	}{
		{
			name: "cross_session_replay",
			mutate: func(r *testrelay.Fixture) *v1.Envelope {
				return r.SessionSnapshotWireForMachine("other-session", r.M1, snap1000)
			},
		},
		{
			name: "modified_header_seq",
			mutate: func(r *testrelay.Fixture) *v1.Envelope {
				badSnap := proto.CloneOf(snap1000)
				badSnap.ThroughSeq = 999
				// Envelope header has seq=1000 while inner ThroughSeq=999 -> rejected by ValidateAndDecodeBody!
				return r.Seal(r.Machines[0], r.SessionSeed(sid), testrelay.MarshalStd(badSnap), 16, r.M1, sid, "", 1000)
			},
		},
		{
			name: "corrupted_ciphertext",
			mutate: func(r *testrelay.Fixture) *v1.Envelope {
				tampered := proto.CloneOf(r.SessionSnapshotWire(sid, snap1000))
				tampered.Ciphertext[0] ^= 0xff
				return tampered
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := bootConnectedCore(t, 30_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
				m := r.MachineWire(r.M1, false, 29_500, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})
				s := r.SessionWire(sid, r.M1, 1200, 29_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
				return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
			})
			c := fx.core
			r := fx.relay

			wireTail := make([]*v1.StoredEvent, 0, 500)
			for _, ev := range events[700:1200] {
				wireTail = append(wireTail, r.StoredEventWire(sid, ev.Seq, ev))
			}

			wb := c.Dispatch(&corev1.Event{
				NowMs: 30_100, MonoMs: 30_100,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
					SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
				}}},
			})
			cr := findCacheReadEvents(wb.Effects)[0]
			mb := c.Dispatch(&corev1.Event{
				NowMs: 30_110, MonoMs: 30_110,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
					CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr.OpId, SessionId: sid},
				}}},
			})
			rpc := findGetEventsRpcs(mb.Effects)[0]

			badEnv := tc.mutate(r)
			tb := c.Dispatch(&corev1.Event{
				NowMs: 30_120, MonoMs: 30_120,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{
						OpId: rpc.opID,
						ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
							Events:          wireTail,
							SessionSnapshot: badEnv,
							HasEarlier:      true,
						}),
					},
				}}},
			})
			all := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 30_125, tb.Effects)

			// 1. Bad snapshot MUST NOT be persisted to local cache!
			for _, w := range findCacheWriteEvents(all) {
				if len(w.RawSnapshot) > 0 {
					t.Fatalf("%s: tampered snapshot must never be written to local cache", tc.name)
				}
			}
			// 2. Session MUST fail closed with explicit invalid-ciphertext error and MUST NOT anchor on bad snapshot!
			if buf := c.m.sync.Buffer(sid); buf != nil && buf.AnchorSeq() > 0 {
				t.Fatalf("%s: session must never anchor on tampered snapshot (anchorSeq=%d)", tc.name, buf.AnchorSeq())
			}
			vmBad, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
			if vmBad.GetSession().GetTimeline().GetError() == nil {
				t.Fatalf("%s: expected fail-closed timeline error on tampered relay snapshot, got %+v", tc.name, vmBad.GetSession().GetTimeline())
			}
		})
	}
}
