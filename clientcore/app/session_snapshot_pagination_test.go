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
	// Switch to async external crypto batches (InlineCrypto=false) so Stage B exercises real async storedEventsEarlierCache/Page!
	c.Dispatch(&corev1.Event{
		NowMs: 50_040, MonoMs: 50_040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      r.Account,
				DeviceId:     r.Client.ID,
				Server:       "https://relay.example.com",
				InlineCrypto: false,
				Foreground:   true,
			},
		}}},
	})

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
		persistedEvents += len(w.Rows)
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
	if !vm.GetTimeline().GetCanLoadEarlier() || vm.GetTimeline().GetLoadingEarlier() {
		t.Fatalf("expected CanLoadEarlier=true, LoadingEarlier=false, got can=%v loading=%v", vm.GetTimeline().GetCanLoadEarlier(), vm.GetTimeline().GetLoadingEarlier())
	}
	if !vm.GetTimeline().GetLoaded() || vm.GetTimeline().GetTopBanner() != nil || vm.GetTimeline().GetBottomBanner() != nil {
		t.Fatalf("expected anchored timeline (loaded=true, no banners), got %+v", vm.GetTimeline())
	}
	if snap := c.m.sync.SessionSnapshot(sid); snap.Projection == nil || snap.Projection.ForkSourceTitles["parent-sess-1"] != "Pre-K Forked Title" {
		t.Fatalf("expected pre-K fork source title preserved in projection, got %+v", snap.Projection)
	}
	if !vm.GetDock().GetHasItem() || vm.GetDock().GetApproval().GetApprovalId() != "ap-live-1190" {
		t.Fatalf("expected pending approval ap-live-1190 in dock, got %+v", vm.GetDock())
	}
	var sawCrossWindowTool bool
	for _, it := range vm.GetTimeline().GetItems() {
		if tc := it.GetToolCall(); tc != nil && strings.Contains(tc.GetLine().GetLiteral(), "cross-window build") {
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
	vmLoading, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 1000}}}})
	if !vmLoading.GetSession().GetTimeline().GetLoadingEarlier() {
		t.Fatal("expected LoadingEarlier=true while pagination is in flight")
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
	if !vm1.GetSession().GetTimeline().GetCanLoadEarlier() || vm1.GetSession().GetTimeline().GetLoadingEarlier() || vm1.GetSession().GetTimeline().GetWindowFirstSeq() != 501 {
		t.Fatalf("after step 1 expected firstSeq=501 canLoad=true loading=false, got firstSeq=%d can=%v loading=%v",
			vm1.GetSession().GetTimeline().GetWindowFirstSeq(), vm1.GetSession().GetTimeline().GetCanLoadEarlier(), vm1.GetSession().GetTimeline().GetLoadingEarlier())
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
	if vmFull.GetSession().GetTimeline().GetCanLoadEarlier() || vmFull.GetSession().GetTimeline().GetLoadingEarlier() {
		t.Fatalf("expected CanLoadEarlier=false at seq=1, got can=%v loading=%v", vmFull.GetSession().GetTimeline().GetCanLoadEarlier(), vmFull.GetSession().GetTimeline().GetLoadingEarlier())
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
	if !vmWarm.GetSession().GetTimeline().GetCanLoadEarlier() || !vmWarm.GetSession().GetDock().GetHasItem() {
		t.Fatalf("warm open expected anchored view with CanLoadEarlier=true and pending approval dock, got %+v", vmWarm.GetSession())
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
			if vmBad.GetSession().GetTimeline().GetBottomBanner() == nil {
				t.Fatalf("%s: expected fail-closed timeline bottom banner on tampered relay snapshot, got %+v", tc.name, vmBad.GetSession().GetTimeline())
			}
		})
	}
}

func TestReconnectPreservesContiguousLoadedWindowAcross500EventJump(t *testing.T) {
	const sid = "sess-reconnect-preserve"
	baseEvents, snap1000 := buildRich1200Events(sid)

	// Extend session to 2001 events with a newer snapshot at ThroughSeq=1800.
	red := projection.FromSnapshot(v1.Agent_AGENT_CLAUDE, snap1000)
	red.Append(baseEvents[1000:1200])
	allEvents := append([]*v1.Event(nil), baseEvents...)
	var snap1800 *v1.SessionHistorySnapshot
	for seq := uint64(1201); seq <= 2001; seq++ {
		ev := &v1.Event{
			SessionId: sid,
			Seq:       seq,
			Time:      &timestamppb.Timestamp{Seconds: 1_790_000_000 + int64(seq)},
			Kind:      &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: fmt.Sprintf("post-gap msg %d", seq)}},
		}
		if seq == 1995 {
			ev.Kind = &v1.Event_ApprovalResolved{ApprovalResolved: &v1.ApprovalResolved{
				ApprovalId: "ap-live-1190",
				Decision:   v1.ApprovalDecision_APPROVAL_DECISION_ALLOW,
			}}
		}
		allEvents = append(allEvents, ev)
		red.Append([]*v1.Event{ev})
		if seq == 1800 {
			snap1800 = red.ExportSnapshot(1800)
		}
	}

	fx := bootConnectedCore(t, 40_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		m := r.MachineWire(r.M1, true, 39_500, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})
		s := r.SessionWire(sid, r.M1, 1200, 39_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
	})
	c := fx.core
	r := fx.relay
	// Switch to async external crypto batches (InlineCrypto=false) so Stage B exercises real async storedEventsEarlierCache/Page!
	c.Dispatch(&corev1.Event{
		NowMs: 50_040, MonoMs: 50_040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      r.Account,
				DeviceId:     r.Client.ID,
				Server:       "https://relay.example.com",
				InlineCrypto: false,
				Foreground:   true,
			},
		}}},
	})

	wireAll := make([]*v1.StoredEvent, len(allEvents))
	for i, ev := range allEvents {
		wireAll[i] = r.StoredEventWire(sid, ev.Seq, ev)
	}

	// 1. Cold-open [701..1200] + snap1000, then paginate upward to [501..1200].
	wb := c.Dispatch(&corev1.Event{
		NowMs: 40_100, MonoMs: 40_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	cr := findCacheReadEvents(wb.Effects)[0]
	mb := c.Dispatch(&corev1.Event{
		NowMs: 40_110, MonoMs: 40_110,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr.OpId, SessionId: sid},
		}}},
	})
	tailRpc := findGetEventsRpcs(mb.Effects)[0]
	tb := c.Dispatch(&corev1.Event{
		NowMs: 40_120, MonoMs: 40_120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: tailRpc.opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:          wireAll[700:1200],
					SessionSnapshot: r.SessionSnapshotWire(sid, snap1000),
					HasEarlier:      true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 40_125, tb.Effects)

	up := c.Dispatch(&corev1.Event{
		NowMs: 40_130, MonoMs: 40_130,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	upCr := findCacheReadEvents(up.Effects)[0]
	upMiss := c.Dispatch(&corev1.Event{
		NowMs: 40_135, MonoMs: 40_135,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: upCr.OpId, SessionId: sid},
		}}},
	})
	upRpc := findGetEventsRpcs(upMiss.Effects)[0]
	upDone := c.Dispatch(&corev1.Event{
		NowMs: 40_140, MonoMs: 40_140,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: upRpc.opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:     wireAll[500:700],
					HasEarlier: true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 40_145, upDone.Effects)

	if buf := c.m.sync.Buffer(sid); buf.WindowStartSeq() != 501 || buf.WindowEndSeq() != 1200 {
		t.Fatalf("precondition failed: want [501..1200], got [%d..%d]", buf.WindowStartSeq(), buf.WindowEndSeq())
	}

	// 2. Simulate ServerLastSeq jumping to 2000 (> 1200 + 500) plus an out-of-order live event 2001 in pending!
	updFrame := testrelay.MarshalStd(&v1.ServerFrame{
		Kind: &v1.ServerFrame_SessionUpdated{
			SessionUpdated: &v1.SessionUpdated{
				Session: r.SessionWire(sid, r.M1, 2000, 40_200, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil),
			},
		},
	})
	updBatch := c.Dispatch(&corev1.Event{
		NowMs: 40_200, MonoMs: 40_200,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: fx.legID, RawServerFrame: updFrame},
		}}},
	})
	updEffs := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 40_205, updBatch.Effects)
	catchupRpcs := findGetEventsRpcs(updEffs)
	if len(catchupRpcs) != 1 || catchupRpcs[0].req.AfterSeq != 1200 {
		t.Fatalf("expected forward catch-up from after_seq=1200 (never tail-jumping over loaded history!), got %+v", catchupRpcs)
	}

	// Deliver live event 2001 while page 1 [1201..1700] is in flight.
	live2001 := testrelay.MarshalStd(&v1.ServerFrame{
		Kind: &v1.ServerFrame_EventsAppended{
			EventsAppended: &v1.EventsAppended{
				MachineId: r.M1,
				SessionId: sid,
				Events:    []*v1.StoredEvent{wireAll[2000]},
			},
		},
	})
	lb := c.Dispatch(&corev1.Event{
		NowMs: 40_210, MonoMs: 40_210,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: fx.legID, RawServerFrame: live2001},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 40_212, lb.Effects)

	// Deliver page 1 [1201..1700] WITH remote snap1800 (ThroughSeq=1800 > 1700, while pending holds 2001!).
	p1 := c.Dispatch(&corev1.Event{
		NowMs: 40_220, MonoMs: 40_220,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: catchupRpcs[0].opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:          wireAll[1200:1700],
					More:            true,
					HasEarlier:      true,
					SessionSnapshot: r.SessionSnapshotWire(sid, snap1800),
				}),
			},
		}}},
	})
	p1Effs := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 40_225, p1.Effects)
	if buf := c.m.sync.Buffer(sid); buf.WindowStartSeq() != 501 || buf.WindowEndSeq() != 1700 {
		t.Fatalf("page 1 must preserve [501..1700] without dropping b.events on snap1800, got [%d..%d]", buf.WindowStartSeq(), buf.WindowEndSeq())
	}
	p2Rpcs := findGetEventsRpcs(p1Effs)
	if len(p2Rpcs) != 1 || p2Rpcs[0].req.AfterSeq != 1700 {
		t.Fatalf("expected page 2 GetEvents(after_seq=1700), got %+v", p2Rpcs)
	}

	// Deliver page 2 [1701..2000], draining pending 2001 seamlessly!
	p2 := c.Dispatch(&corev1.Event{
		NowMs: 40_230, MonoMs: 40_230,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: p2Rpcs[0].opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:     wireAll[1700:2000],
					More:       false,
					HasEarlier: true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 40_235, p2.Effects)

	buf := c.m.sync.Buffer(sid)
	if buf.WindowStartSeq() != 501 || buf.WindowEndSeq() != 2001 || len(buf.ShownEvents()) != 1501 {
		t.Fatalf("expected preserved contiguous window [501..2001] (1501 events), got [%d..%d] (%d events)",
			buf.WindowStartSeq(), buf.WindowEndSeq(), len(buf.ShownEvents()))
	}
	vmFinal, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 200}}}})
	if vmFinal.GetSession().GetDock().GetKind() == corev1.SessionDockKind_SESSION_DOCK_KIND_APPROVAL {
		t.Fatalf("expected approval ap-live-1190 resolved at seq=1995 in reducer, got dock=%+v", vmFinal.GetSession().GetDock())
	}
}

func TestLoadEarlierLifecycleStopStartResetsLoadingEarlierAcrossAllStages(t *testing.T) {
	const sid = "sess-lifecycle-earlier"
	events, snap1000 := buildRich1200Events(sid)

	fx := bootConnectedCore(t, 50_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		m := r.MachineWire(r.M1, false, 49_500, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})
		s := r.SessionWire(sid, r.M1, 1200, 49_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
	})
	c := fx.core
	r := fx.relay
	// Switch to async external crypto batches (InlineCrypto=false) so Stage B exercises real async storedEventsEarlierCache/Page!
	c.Dispatch(&corev1.Event{
		NowMs: 50_040, MonoMs: 50_040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      r.Account,
				DeviceId:     r.Client.ID,
				Server:       "https://relay.example.com",
				InlineCrypto: false,
				Foreground:   true,
			},
		}}},
	})

	wireEvents := make([]*v1.StoredEvent, len(events))
	for i, ev := range events {
		wireEvents[i] = r.StoredEventWire(sid, ev.Seq, ev)
	}

	// Cold-anchor at [701..1200].
	wb := c.Dispatch(&corev1.Event{
		NowMs: 50_100, MonoMs: 50_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	cr0 := findCacheReadEvents(wb.Effects)[0]
	mb := c.Dispatch(&corev1.Event{
		NowMs: 50_110, MonoMs: 50_110,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr0.OpId, SessionId: sid},
		}}},
	})
	rpc0 := findGetEventsRpcs(mb.Effects)[0]
	tb := c.Dispatch(&corev1.Event{
		NowMs: 50_120, MonoMs: 50_120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: rpc0.opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:          wireEvents[700:1200],
					SessionSnapshot: r.SessionSnapshotWire(sid, snap1000),
					HasEarlier:      true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 50_125, tb.Effects)

	// Stage A: Start loadEarlier -> STOP while CacheReadEvents is in flight -> late cache response must NOT stick loadingEarlier or set fetchError.
	sA := c.Dispatch(&corev1.Event{
		NowMs: 50_200, MonoMs: 50_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	crA := findCacheReadEvents(sA.Effects)[0]
	c.Dispatch(&corev1.Event{
		NowMs: 50_205, MonoMs: 50_205,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 50_210, MonoMs: 50_210,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: crA.OpId, SessionId: sid},
		}}},
	})
	vmA, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 1000}}}})
	if vmA.GetSession().GetTimeline().GetLoadingEarlier() || vmA.GetSession().GetTimeline().GetTopBanner() != nil || vmA.GetSession().GetTimeline().GetBottomBanner() != nil {
		t.Fatalf("Stage A: STOP left loadingEarlier=%v top=%+v bottom=%+v", vmA.GetSession().GetTimeline().GetLoadingEarlier(), vmA.GetSession().GetTimeline().GetTopBanner(), vmA.GetSession().GetTimeline().GetBottomBanner())
	}

	// Re-START and bring connection back up.
	bringUp := func(now int64) {
		t.Helper()
		c.m.sync.SecurityEngine().SetAuthToken("tok-p24", now+7*86_400_000)
		stB := c.Dispatch(&corev1.Event{
			NowMs: now, MonoMs: now,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		curNow := now + 2
		stEffs := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, curNow, stB.Effects)
		leg := testrelay.FindOpenStreamLeg(stEffs)
		if leg == 0 {
			for _, ef := range stEffs {
				if st := ef.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_RECONNECT {
					curNow = now + st.DelayMs + 3
					tb := c.Dispatch(&corev1.Event{
						NowMs: curNow, MonoMs: curNow,
						Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
							TimerFired: &corev1.TimerFiredEvent{TimerId: st.TimerId, Kind: st.Kind, Key: st.Key},
						}}},
					})
					curNow++
					tEffs := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, curNow, tb.Effects)
					leg = testrelay.FindOpenStreamLeg(tEffs)
				}
			}
		}
		if leg == 0 {
			t.Fatalf("bringUp(%d): expected OpenStreamEffect, got %+v", now, stEffs)
		}
		curNow += 5
		sr := c.Dispatch(&corev1.Event{
			NowMs: curNow, MonoMs: curNow,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
				StreamReady: &corev1.StreamReadyEvent{LegId: leg, ServerTimeMs: curNow},
			}}},
		})
		ops := testrelay.FindRefreshOps(sr.Effects)
		curNow += 3
		lb := deliverAppRefresh(c, curNow, ops,
			[]*v1.Machine{r.MachineWire(r.M1, false, curNow, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})},
			[]*v1.RemoteSession{r.SessionWire(sid, r.M1, 1200, curNow, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)},
			nil, nil,
		)
		curNow += 2
		r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, curNow, lb.Effects)
		// Settle any automatic forward catch-up GetEvents triggered on StreamReady for watched session.
		for _, g := range findGetEventsRpcs(sr.Effects) {
			curNow += 2
			db := c.Dispatch(&corev1.Event{
				NowMs: curNow, MonoMs: curNow,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{
						OpId:          g.opID,
						ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{HasEarlier: true}),
					},
				}}},
			})
			curNow++
			r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, curNow, db.Effects)
		}
	}
	bringUp(51_000)

	// Stage B: Start loadEarlier -> deliver cached events so async OpenBatch (storedEventsEarlierCache) is pending -> STOP before pumping crypto!
	sB := c.Dispatch(&corev1.Event{
		NowMs: 52_000, MonoMs: 52_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	crB := findCacheReadEvents(sB.Effects)[0]
	rawPage := make([][]byte, 0, 50)
	for _, se := range wireEvents[650:700] {
		rawPage = append(rawPage, testrelay.MarshalStd(se))
	}
	hitB := c.Dispatch(&corev1.Event{
		NowMs: 52_005, MonoMs: 52_005,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: crB.OpId, SessionId: sid, RawEvents: rawPage},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 52_008, MonoMs: 52_008,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	// Deliver the stale OpenBatch completion after STOP!
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 52_010, hitB.Effects)
	vmB, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 1000}}}})
	if vmB.GetSession().GetTimeline().GetLoadingEarlier() || vmB.GetSession().GetTimeline().GetTopBanner() != nil || vmB.GetSession().GetTimeline().GetBottomBanner() != nil {
		t.Fatalf("Stage B: stale crypto after STOP left loadingEarlier=%v top=%+v bottom=%+v",
			vmB.GetSession().GetTimeline().GetLoadingEarlier(), vmB.GetSession().GetTimeline().GetTopBanner(), vmB.GetSession().GetTimeline().GetBottomBanner())
	}

	// Stage C: Re-START and verify a fresh SessionLoadEarlier succeeds cleanly!
	bringUp(53_000)
	sC := c.Dispatch(&corev1.Event{
		NowMs: 54_000, MonoMs: 54_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	crC := findCacheReadEvents(sC.Effects)[0]
	missC := c.Dispatch(&corev1.Event{
		NowMs: 54_005, MonoMs: 54_005,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: crC.OpId, SessionId: sid},
		}}},
	})
	rpcCList := findGetEventsRpcs(missC.Effects)
	if len(rpcCList) != 1 || rpcCList[0].req.BeforeSeq != 701 {
		t.Fatalf("Stage C: expected GetEvents(before_seq=701), got %+v", rpcCList)
	}
	rpcC := rpcCList[0]
	doneC := c.Dispatch(&corev1.Event{
		NowMs: 54_010, MonoMs: 54_010,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: rpcC.opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:     wireEvents[500:700],
					HasEarlier: true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 54_015, doneC.Effects)
	vmC, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 1000}}}})
	if vmC.GetSession().GetTimeline().GetLoadingEarlier() || vmC.GetSession().GetTimeline().GetWindowFirstSeq() != 501 {
		t.Fatalf("Stage C: expected clean upward pagination to 501 after restart, got loading=%v firstSeq=%d",
			vmC.GetSession().GetTimeline().GetLoadingEarlier(), vmC.GetSession().GetTimeline().GetWindowFirstSeq())
	}
}

func TestRetrySessionHistorySeparatedFromLoadEarlierSessionHistory(t *testing.T) {
	const sid = "sess-retry-vs-earlier"
	events, snap1000 := buildRich1200Events(sid)
	// Add 2 more events [1201..1202] for tail gap test.
	for seq := uint64(1201); seq <= 1202; seq++ {
		events = append(events, &v1.Event{
			SessionId: sid,
			Seq:       seq,
			Time:      &timestamppb.Timestamp{Seconds: 1_790_000_000 + int64(seq)},
			Kind:      &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: fmt.Sprintf("tail %d", seq)}},
		})
	}

	fx := bootConnectedCore(t, 60_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		m := r.MachineWire(r.M1, true, 59_500, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})
		s := r.SessionWire(sid, r.M1, 1200, 59_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
	})
	c := fx.core
	r := fx.relay
	// Switch to async external crypto batches (InlineCrypto=false) so Stage B exercises real async storedEventsEarlierCache/Page!
	c.Dispatch(&corev1.Event{
		NowMs: 50_040, MonoMs: 50_040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      r.Account,
				DeviceId:     r.Client.ID,
				Server:       "https://relay.example.com",
				InlineCrypto: false,
				Foreground:   true,
			},
		}}},
	})

	wireEvents := make([]*v1.StoredEvent, len(events))
	for i, ev := range events {
		wireEvents[i] = r.StoredEventWire(sid, ev.Seq, ev)
	}

	// Anchor at [701..1200].
	wb := c.Dispatch(&corev1.Event{
		NowMs: 60_100, MonoMs: 60_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	cr0 := findCacheReadEvents(wb.Effects)[0]
	mb := c.Dispatch(&corev1.Event{
		NowMs: 60_110, MonoMs: 60_110,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr0.OpId, SessionId: sid},
		}}},
	})
	rpc0 := findGetEventsRpcs(mb.Effects)[0]
	tb := c.Dispatch(&corev1.Event{
		NowMs: 60_120, MonoMs: 60_120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: rpc0.opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:          wireEvents[700:1200],
					SessionSnapshot: r.SessionSnapshotWire(sid, snap1000),
					HasEarlier:      true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 60_125, tb.Effects)

	// 1. ServerLastSeq advances to 1202 -> forward GetEvents(after_seq=1200) fails!
	updFrame := testrelay.MarshalStd(&v1.ServerFrame{
		Kind: &v1.ServerFrame_SessionUpdated{
			SessionUpdated: &v1.SessionUpdated{
				Session: r.SessionWire(sid, r.M1, 1202, 60_200, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil),
			},
		},
	})
	ub := c.Dispatch(&corev1.Event{
		NowMs: 60_200, MonoMs: 60_200,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: fx.legID, RawServerFrame: updFrame},
		}}},
	})
	uEffs := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 60_205, ub.Effects)
	fwdRpc := findGetEventsRpcs(uEffs)[0]
	c.Dispatch(&corev1.Event{
		NowMs: 60_210, MonoMs: 60_210,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               fwdRpc.opID,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
				DiagnosticMessage:  "network down",
			},
		}}},
	})
	vmGap, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 1000}}}})
	if vmGap.GetSession().GetTimeline().GetBottomBanner() == nil || !vmGap.GetSession().GetTimeline().GetBottomBanner().GetCanRetry() {
		t.Fatalf("expected retryable BottomBanner on tail catch-up failure, got %+v", vmGap.GetSession().GetTimeline())
	}
	if vmGap.GetSession().GetTimeline().GetTopBanner() != nil {
		t.Fatalf("expected TopBanner=nil on tail catch-up failure, got %+v", vmGap.GetSession().GetTimeline().GetTopBanner())
	}

	// Dispatching SessionRetryLoad MUST retry forward catch-up (after_seq=1200), NOT upward pagination (before_seq=701)!
	retryTail := c.Dispatch(&corev1.Event{
		NowMs: 60_220, MonoMs: 60_220,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRetryLoad{
			SessionRetryLoad: &corev1.SessionRetryLoadAction{SessionId: sid},
		}}},
	})
	if len(findCacheReadEvents(retryTail.Effects)) != 0 {
		t.Fatalf("SessionRetryLoad on tail gap must NOT trigger upward CacheReadEvents: %+v", findCacheReadEvents(retryTail.Effects))
	}
	retryRpcs := findGetEventsRpcs(retryTail.Effects)
	if len(retryRpcs) != 1 || retryRpcs[0].req.AfterSeq != 1200 || retryRpcs[0].req.BeforeSeq != 0 {
		t.Fatalf("expected forward GetEvents(after_seq=1200) on SessionRetryLoad, got %+v", retryRpcs)
	}
	rbDone := c.Dispatch(&corev1.Event{
		NowMs: 60_225, MonoMs: 60_225,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: retryRpcs[0].opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:     wireEvents[1200:1202],
					HasEarlier: true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 60_230, rbDone.Effects)

	// 2. Now fail an upward SessionLoadEarlier(before_seq=701) -> SessionRetryLoad retries the failed upward page!
	up1 := c.Dispatch(&corev1.Event{
		NowMs: 60_300, MonoMs: 60_300,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	upCr1 := findCacheReadEvents(up1.Effects)[0]
	upMiss1 := c.Dispatch(&corev1.Event{
		NowMs: 60_305, MonoMs: 60_305,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: upCr1.OpId, SessionId: sid},
		}}},
	})
	upRpc1 := findGetEventsRpcs(upMiss1.Effects)[0]
	c.Dispatch(&corev1.Event{
		NowMs: 60_310, MonoMs: 60_310,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               upRpc1.opID,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT,
				DiagnosticMessage:  "timeout",
			},
		}}},
	})
	vmUpErr, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 1000}}}})
	if vmUpErr.GetSession().GetTimeline().GetTopBanner() == nil || !vmUpErr.GetSession().GetTimeline().GetTopBanner().GetCanRetry() {
		t.Fatalf("expected retryable TopBanner on upward load failure, got %+v", vmUpErr.GetSession().GetTimeline())
	}
	if vmUpErr.GetSession().GetTimeline().GetBottomBanner() != nil || vmUpErr.GetSession().GetTimeline().GetCanAutoLoadEarlier() {
		t.Fatalf("expected BottomBanner=nil and CanAutoLoadEarlier=false on upward load failure, got %+v", vmUpErr.GetSession().GetTimeline())
	}
	retryEarlier := c.Dispatch(&corev1.Event{
		NowMs: 60_320, MonoMs: 60_320,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRetryLoad{
			SessionRetryLoad: &corev1.SessionRetryLoadAction{SessionId: sid},
		}}},
	})
	retryCr := findCacheReadEvents(retryEarlier.Effects)
	if len(retryCr) != 1 || retryCr[0].BeforeSeq != 701 {
		t.Fatalf("expected SessionRetryLoad after failed upward page to retry upward before_seq=701, got %+v", retryCr)
	}
}

func TestCacheBackfillMaintainsAwaitingCacheFlag(t *testing.T) {
	const sid = "sess-cache-awaiting"
	events, _ := buildRich1200Events(sid)

	fx := bootConnectedCore(t, 70_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		m := r.MachineWire(r.M1, true, 69_500, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})
		s := r.SessionWire(sid, r.M1, 210, 69_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
	})
	c := fx.core
	r := fx.relay
	// Switch to async external crypto batches (InlineCrypto=false) so Stage B exercises real async storedEventsEarlierCache/Page!
	c.Dispatch(&corev1.Event{
		NowMs: 50_040, MonoMs: 50_040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      r.Account,
				DeviceId:     r.Client.ID,
				Server:       "https://relay.example.com",
				InlineCrypto: false,
				Foreground:   true,
			},
		}}},
	})

	// Cache holds newest 128 events [73..200] (no snapshot, firstSeq=73 > 1), while ServerLastSeq=210.
	newest128 := make([][]byte, 0, 128)
	for _, ev := range events[72:200] {
		newest128 = append(newest128, testrelay.MarshalStd(r.StoredEventWire(sid, ev.Seq, ev)))
	}
	wb := c.Dispatch(&corev1.Event{
		NowMs: 70_100, MonoMs: 70_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	cr0 := findCacheReadEvents(wb.Effects)[0]
	lb := c.Dispatch(&corev1.Event{
		NowMs: 70_110, MonoMs: 70_110,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      cr0.OpId,
				SessionId: sid,
				RawEvents: newest128,
			},
		}}},
	})
	all := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 70_115, lb.Effects)
	bfReads := findCacheReadEvents(all)
	if len(bfReads) != 1 || bfReads[0].Newest || bfReads[0].AfterSeq != 0 {
		t.Fatalf("expected backfill CacheReadEvents(newest=false, after_seq=0), got %+v", bfReads)
	}
	// Parallel newer fetch for (200..210] must also start!
	newerRpcs := findGetEventsRpcs(all)
	if len(newerRpcs) != 1 || newerRpcs[0].req.AfterSeq != 200 {
		t.Fatalf("expected parallel eventFetchNewer GetEvents(after_seq=200), got %+v", newerRpcs)
	}
	snap := c.m.sync.SessionSnapshot(sid)
	if !snap.AwaitingCache || !snap.Backfilling {
		t.Fatalf("expected AwaitingCache=true and Backfilling=true while backfill CacheReadEvents is in flight, got awaiting=%v backfilling=%v",
			snap.AwaitingCache, snap.Backfilling)
	}
}

func TestServerHasEarlierFalseHidesLoadEarlierButtonAboveSeqOne(t *testing.T) {
	const sid = "sess-no-earlier-server"
	events, snap1000 := buildRich1200Events(sid)

	fx := bootConnectedCore(t, 80_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		m := r.MachineWire(r.M1, false, 79_500, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})
		s := r.SessionWire(sid, r.M1, 1200, 79_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
	})
	c := fx.core
	r := fx.relay
	// Switch to async external crypto batches (InlineCrypto=false) so Stage B exercises real async storedEventsEarlierCache/Page!
	c.Dispatch(&corev1.Event{
		NowMs: 50_040, MonoMs: 50_040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      r.Account,
				DeviceId:     r.Client.ID,
				Server:       "https://relay.example.com",
				InlineCrypto: false,
				Foreground:   true,
			},
		}}},
	})

	wireEvents := make([]*v1.StoredEvent, len(events))
	for i, ev := range events {
		wireEvents[i] = r.StoredEventWire(sid, ev.Seq, ev)
	}

	wb := c.Dispatch(&corev1.Event{
		NowMs: 80_100, MonoMs: 80_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	cr0 := findCacheReadEvents(wb.Effects)[0]
	mb := c.Dispatch(&corev1.Event{
		NowMs: 80_110, MonoMs: 80_110,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr0.OpId, SessionId: sid},
		}}},
	})
	rpc0 := findGetEventsRpcs(mb.Effects)[0]
	tb := c.Dispatch(&corev1.Event{
		NowMs: 80_120, MonoMs: 80_120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: rpc0.opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:          wireEvents[700:1200],
					SessionSnapshot: r.SessionSnapshotWire(sid, snap1000),
					HasEarlier:      true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 80_125, tb.Effects)

	// Paginate upward before 701; server returns [501..700] with HasEarlier=false (no events < 501 stored on server).
	up := c.Dispatch(&corev1.Event{
		NowMs: 80_200, MonoMs: 80_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	upCr := findCacheReadEvents(up.Effects)[0]
	upMiss := c.Dispatch(&corev1.Event{
		NowMs: 80_205, MonoMs: 80_205,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: upCr.OpId, SessionId: sid},
		}}},
	})
	upRpc := findGetEventsRpcs(upMiss.Effects)[0]
	upDone := c.Dispatch(&corev1.Event{
		NowMs: 80_210, MonoMs: 80_210,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: upRpc.opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:     wireEvents[500:700],
					HasEarlier: false,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 80_215, upDone.Effects)

	vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{
		Session: &corev1.SessionScreenRequest{SessionId: sid, Window: &corev1.SessionWindowRequest{Limit: 1000}},
	}})
	if vm.GetSession().GetTimeline().GetWindowFirstSeq() != 501 {
		t.Fatalf("expected WindowFirstSeq=501, got %d", vm.GetSession().GetTimeline().GetWindowFirstSeq())
	}
	if vm.GetSession().GetTimeline().GetCanLoadEarlier() || vm.GetSession().GetTimeline().GetCanAutoLoadEarlier() {
		t.Fatalf("expected CanLoadEarlier=false and CanAutoLoadEarlier=false when server reported HasEarlier=false, got can=%v auto=%v",
			vm.GetSession().GetTimeline().GetCanLoadEarlier(), vm.GetSession().GetTimeline().GetCanAutoLoadEarlier())
	}
	noop := c.Dispatch(&corev1.Event{
		NowMs: 80_220, MonoMs: 80_220,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
		}}},
	})
	if len(findCacheReadEvents(noop.Effects)) != 0 || len(findGetEventsRpcs(noop.Effects)) != 0 {
		t.Fatal("expected subsequent SessionLoadEarlier to be a no-op once noEarlierOnServer is recorded")
	}
}

func TestCoreManagedWindowPaginationAndNearTopAutoLoad(t *testing.T) {
	const sid = "sess-managed-window"
	events, snap1000 := buildRich1200Events(sid)
	// Keep 120 newest events [1081..1200] anchored at snapshot 1000? Snapshot must cover <= first seq (1081),
	// so anchor at snapshot 1000 with events [1001..1120] (120 events, WindowStartSeq=1001 > 1).
	fx := bootConnectedCore(t, 90_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		m := r.MachineWire(r.M1, false, 89_500, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})
		s := r.SessionWire(sid, r.M1, 1120, 89_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		s1 := r.SessionWire("s-other-1", r.M1, 1, 89_500, 0, &v1.Session{Id: "s-other-1", Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		s2 := r.SessionWire("s-other-2", r.M1, 1, 89_500, 0, &v1.Session{Id: "s-other-2", Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s, s1, s2}, nil
	})
	c := fx.core
	r := fx.relay

	wireEvents := make([]*v1.StoredEvent, 0, 1120)
	for _, ev := range events[:1120] {
		wireEvents = append(wireEvents, r.StoredEventWire(sid, ev.Seq, ev))
	}
	wireSnap := r.SessionSnapshotWire(sid, snap1000)

	watch := c.Dispatch(&corev1.Event{
		NowMs: 90_100, MonoMs: 90_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	cr := findCacheReadEvents(watch.Effects)[0]
	miss := c.Dispatch(&corev1.Event{
		NowMs: 90_105, MonoMs: 90_105,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr.OpId, SessionId: sid},
		}}},
	})
	rpc := findGetEventsRpcs(miss.Effects)[0]
	done := c.Dispatch(&corev1.Event{
		NowMs: 90_110, MonoMs: 90_110,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: rpc.opID,
				ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
					Events:          wireEvents[1000:1120],
					SessionSnapshot: wireSnap,
					HasEarlier:      true,
				}),
			},
		}}},
	})
	r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 90_115, done.Effects)

	// 1. Default managed window (Limit: 0) shows 80 items out of >80 buffered items.
	vm0, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
	tl0 := vm0.GetSession().GetTimeline()
	if len(tl0.GetItems()) != 80 || tl0.GetTotalItems() <= 80 || !tl0.GetCanLoadEarlier() || !tl0.GetCanAutoLoadEarlier() {
		t.Fatalf("initial managed window: items=%d total=%d canLoad=%v canAuto=%v",
			len(tl0.GetItems()), tl0.GetTotalItems(), tl0.GetCanLoadEarlier(), tl0.GetCanAutoLoadEarlier())
	}

	// 2. Auto near-top expands local WindowLimit (80 -> 160) with ZERO cache/relay RPC.
	exp1 := c.Dispatch(&corev1.Event{
		NowMs: 90_120, MonoMs: 90_120,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid, Auto: true},
		}}},
	})
	if len(findCacheReadEvents(exp1.Effects)) != 0 || len(findGetEventsRpcs(exp1.Effects)) != 0 {
		t.Fatalf("local window expansion must not trigger cache/relay RPC, got effects=%+v", exp1.Effects)
	}
	// Duplicate burst Auto event before View renders must be ignored (no premature server RPC).
	expBurst := c.Dispatch(&corev1.Event{
		NowMs: 90_121, MonoMs: 90_121,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid, Auto: true},
		}}},
	})
	if len(findCacheReadEvents(expBurst.Effects)) != 0 || len(findGetEventsRpcs(expBurst.Effects)) != 0 {
		t.Fatalf("burst auto event before View must be a no-op, got effects=%+v", expBurst.Effects)
	}

	vm1, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
	tl1 := vm1.GetSession().GetTimeline()
	if len(tl1.GetItems()) != int(tl1.GetTotalItems()) || !tl1.GetCanLoadEarlier() || !tl1.GetCanAutoLoadEarlier() {
		t.Fatalf("after local expansion: items=%d total=%d canLoad=%v canAuto=%v",
			len(tl1.GetItems()), tl1.GetTotalItems(), tl1.GetCanLoadEarlier(), tl1.GetCanAutoLoadEarlier())
	}

	// 3. Next auto near-top hits end of local buffer and triggers upward pagination (before_seq=1001).
	up := c.Dispatch(&corev1.Event{
		NowMs: 90_130, MonoMs: 90_130,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid, Auto: true},
		}}},
	})
	upCr := findCacheReadEvents(up.Effects)
	if len(upCr) != 1 || upCr[0].BeforeSeq != 1001 {
		t.Fatalf("expected upward CacheReadEvents(before_seq=1001), got %+v", upCr)
	}
	// Fail the upward page -> TopBanner appears, and subsequent Auto near-top is suppressed!
	upMiss := c.Dispatch(&corev1.Event{
		NowMs: 90_135, MonoMs: 90_135,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: upCr[0].OpId, SessionId: sid},
		}}},
	})
	upRpc := findGetEventsRpcs(upMiss.Effects)[0]
	c.Dispatch(&corev1.Event{
		NowMs: 90_140, MonoMs: 90_140,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               upRpc.opID,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT,
				DiagnosticMessage:  "timeout",
			},
		}}},
	})
	vmErr, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
	if vmErr.GetSession().GetTimeline().GetTopBanner() == nil || vmErr.GetSession().GetTimeline().GetCanAutoLoadEarlier() {
		t.Fatalf("expected TopBanner and CanAutoLoadEarlier=false after upward failure, got %+v", vmErr.GetSession().GetTimeline())
	}
	autoAfterErr := c.Dispatch(&corev1.Event{
		NowMs: 90_145, MonoMs: 90_145,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
			SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid, Auto: true},
		}}},
	})
	if len(findCacheReadEvents(autoAfterErr.Effects)) != 0 || len(findGetEventsRpcs(autoAfterErr.Effects)) != 0 {
		t.Fatalf("auto load earlier must be suppressed while TopBanner/FetchError is present")
	}

	// 4. Unwatching retains Core's managed WindowLimit for the most recently left sessions (bounded LRU of 2)
	//    so returning to a cached session does not drop its expanded window; leaving 2 other sessions evicts it back to 80.
	c.Dispatch(&corev1.Event{
		NowMs: 90_150, MonoMs: 90_150,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: false},
		}}},
	})
	vmRetained, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
	if len(vmRetained.GetSession().GetTimeline().GetItems()) != int(tl1.GetTotalItems()) {
		t.Fatalf("expected recently-left session to retain expanded %d items, got %d", tl1.GetTotalItems(), len(vmRetained.GetSession().GetTimeline().GetItems()))
	}

	// Open/expand and unwatch two more buffered sessions so sid is evicted from the 2-session recent window cache.
	for i, other := range []string{"s-other-1", "s-other-2"} {
		ts := int64(90_200 + i*50)
		wOther := c.Dispatch(&corev1.Event{
			NowMs: ts, MonoMs: ts,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: other, Watched: true},
			}}},
		})
		if crs := findCacheReadEvents(wOther.Effects); len(crs) > 0 {
			ev1 := &v1.Event{Seq: 1, SessionId: other, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hi"}}}
			c.Dispatch(&corev1.Event{
				NowMs: ts + 5, MonoMs: ts + 5,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
					CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: crs[0].OpId, SessionId: other, RawEvents: [][]byte{testrelay.MarshalStd(ev1)}},
				}}},
			})
		}
		c.m.ensureSessionStore().ensureUI(other).WindowLimit = 160
		c.Dispatch(&corev1.Event{
			NowMs: ts + 10, MonoMs: ts + 10,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: other, Watched: false},
			}}},
		})
	}
	vmReset, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
	if len(vmReset.GetSession().GetTimeline().GetItems()) != 80 {
		t.Fatalf("expected WindowLimit reset to 80 after eviction from 2-session recent cache, got %d items", len(vmReset.GetSession().GetTimeline().GetItems()))
	}

	// 5. WindowLimit retained on unwatch is capped at maxRecentWindowLimit (400) to bound memory.
	c.Dispatch(&corev1.Event{
		NowMs: 90_400, MonoMs: 90_400,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
		}}},
	})
	c.m.ensureSessionStore().ensureUI(sid).WindowLimit = 800
	c.Dispatch(&corev1.Event{
		NowMs: 90_410, MonoMs: 90_410,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: false},
		}}},
	})
	if got := c.m.sessions.uiBySession[sid].WindowLimit; got != 400 {
		t.Fatalf("expected retained WindowLimit capped at 400, got %d", got)
	}
}

func TestTimelineLoadEarlierEdgeCases(t *testing.T) {
	setupAnchored := func(t *testing.T, sid string, fromIdx, toIdx int) (*Core, *testrelay.Fixture) {
		t.Helper()
		events, snap1000 := buildRich1200Events(sid)
		fx := bootConnectedCore(t, 95_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
			m := r.MachineWire(r.M1, false, 94_500, &v1.MachineMeta{Hostname: "Mac", ProtocolVersion: sync.PeerVersion})
			s := r.SessionWire(sid, r.M1, uint64(toIdx), 94_500, 0, &v1.Session{Id: sid, Cwd: "/work/repo", Agent: v1.Agent_AGENT_CLAUDE}, nil)
			return []*v1.Machine{m}, []*v1.RemoteSession{s}, nil
		})
		c, r := fx.core, fx.relay
		wireEvents := make([]*v1.StoredEvent, 0, toIdx-fromIdx)
		for _, ev := range events[fromIdx:toIdx] {
			wireEvents = append(wireEvents, r.StoredEventWire(sid, ev.Seq, ev))
		}
		snapObj := snap1000
		if fromIdx != 1000 {
			red := projection.NewReducer(v1.Agent_AGENT_CLAUDE)
			red.Append(events[:fromIdx])
			snapObj = red.ExportSnapshot(uint64(fromIdx))
		}
		wireSnap := r.SessionSnapshotWire(sid, snapObj)
		watch := c.Dispatch(&corev1.Event{
			NowMs: 95_100, MonoMs: 95_100,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
			}}},
		})
		cr := findCacheReadEvents(watch.Effects)[0]
		miss := c.Dispatch(&corev1.Event{
			NowMs: 95_105, MonoMs: 95_105,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
				CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr.OpId, SessionId: sid},
			}}},
		})
		rpc := findGetEventsRpcs(miss.Effects)[0]
		done := c.Dispatch(&corev1.Event{
			NowMs: 95_110, MonoMs: 95_110,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId: rpc.opID,
					ResponseBytes: testrelay.MarshalStd(&v1.GetEventsResponse{
						Events:          wireEvents,
						SessionSnapshot: wireSnap,
						HasEarlier:      true,
					}),
				},
			}}},
		})
		r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 95_115, done.Effects)
		return c, r
	}

	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "reveal anchor at start of buffer hits server on first click instead of local expansion",
			run: func(t *testing.T) {
				const sid = "sess-reveal-start"
				c, _ := setupAnchored(t, sid, 700, 1000)
				// Reveal near the beginning of [701..1000] so the 80-item window starts at index 0 (seq 701).
				vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{
					Session: &corev1.SessionScreenRequest{
						SessionId: sid,
						Window:    &corev1.SessionWindowRequest{RevealSeq: 706},
					},
				}})
				tl := vm.GetSession().GetTimeline()
				if tl.GetWindowFirstSeq() != 701 || tl.GetTotalItems() <= 80 || !tl.GetCanLoadEarlier() {
					t.Fatalf("unexpected reveal window: firstSeq=%d total=%d canLoad=%v",
						tl.GetWindowFirstSeq(), tl.GetTotalItems(), tl.GetCanLoadEarlier())
				}
				click := c.Dispatch(&corev1.Event{
					NowMs: 95_120, MonoMs: 95_120,
					Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
						SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
					}}},
				})
				crs := findCacheReadEvents(click.Effects)
				if len(crs) != 1 || crs[0].BeforeSeq != 701 {
					t.Fatalf("expected immediate server/cache upward pagination before_seq=701 on first click, got %+v", crs)
				}
			},
		},
		{
			name: "two auto events separated by an unchanged-data render expand only once",
			run: func(t *testing.T) {
				const sid = "sess-auto-dedup-render"
				c, _ := setupAnchored(t, sid, 700, 1000)
				vm0, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
				tl0 := vm0.GetSession().GetTimeline()
				if len(tl0.GetItems()) != 80 {
					t.Fatalf("expected initial 80 items, got %d", len(tl0.GetItems()))
				}
				firstSeq0 := tl0.GetWindowFirstSeq()
				// First auto near-top at firstSeq0 expands WindowLimit 80 -> 160.
				c.Dispatch(&corev1.Event{
					NowMs: 95_120, MonoMs: 95_120,
					Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
						SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid, Auto: true, WindowFirstSeq: firstSeq0},
					}}},
				})
				// Intervening View renders 160 items while underlying data (EventRev/total) did not change.
				// View MUST NOT clear auto-dedup state as a side effect.
				vmMid, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
				firstSeq1 := vmMid.GetSession().GetTimeline().GetWindowFirstSeq()
				if len(vmMid.GetSession().GetTimeline().GetItems()) != 160 || firstSeq1 >= firstSeq0 {
					t.Fatalf("expected mid view with 160 items and earlier firstSeq (< %d), got items=%d firstSeq=%d",
						firstSeq0, len(vmMid.GetSession().GetTimeline().GetItems()), firstSeq1)
				}
				// Second auto event still reporting firstSeq0 (before UI advanced) must be a no-op (stays 160, not 240).
				c.Dispatch(&corev1.Event{
					NowMs: 95_125, MonoMs: 95_125,
					Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
						SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid, Auto: true, WindowFirstSeq: firstSeq0},
					}}},
				})
				vmAfter, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
				if got := len(vmAfter.GetSession().GetTimeline().GetItems()); got != 160 {
					t.Fatalf("expected duplicate auto after intervening render to expand only once (160 items), got %d items", got)
				}
				// Once the window actually advances to firstSeq1, a subsequent auto trigger expands 160 -> 240.
				c.Dispatch(&corev1.Event{
					NowMs: 95_130, MonoMs: 95_130,
					Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
						SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid, Auto: true, WindowFirstSeq: firstSeq1},
					}}},
				})
				vmNext, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
				if got := len(vmNext.GetSession().GetTimeline().GetItems()); got != 240 {
					t.Fatalf("expected auto after window advanced to expand to 240 items, got %d items", got)
				}
			},
		},
		{
			name: "server pagination does not bump WindowLimit when LoadEarlierSessionHistory does not start",
			run: func(t *testing.T) {
				const sid = "sess-no-bump-unstarted"
				c, _ := setupAnchored(t, sid, 1000, 1050)
				vm0, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
				if len(vm0.GetSession().GetTimeline().GetItems()) >= 80 {
					t.Fatalf("expected <80 items in [1001..1050], got %d", len(vm0.GetSession().GetTimeline().GetItems()))
				}
				// Stop sync engine so LoadEarlierSessionHistory returns false without starting a fetch.
				c.Dispatch(&corev1.Event{
					NowMs: 95_120, MonoMs: 95_120,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
					}}},
				})
				beforeLimit := c.m.sessions.uiBySession[sid].WindowLimit
				res := c.Dispatch(&corev1.Event{
					NowMs: 95_125, MonoMs: 95_125,
					Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionLoadEarlier{
						SessionLoadEarlier: &corev1.SessionLoadEarlierAction{SessionId: sid},
					}}},
				})
				if len(findCacheReadEvents(res.Effects)) != 0 {
					t.Fatalf("expected no cache read when sync stopped, got %+v", res.Effects)
				}
				afterLimit := c.m.sessions.uiBySession[sid].WindowLimit
				if afterLimit != beforeLimit {
					t.Fatalf("WindowLimit bumped from %d to %d despite LoadEarlierSessionHistory not starting", beforeLimit, afterLimit)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, tc.run)
	}
}
