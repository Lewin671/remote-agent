package sync

import (
	"math"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func TestTruncateCachedWireEvents_ModesAndUint64Boundaries(t *testing.T) {
	mk := func(seqs ...uint64) []*v1.StoredEvent {
		out := make([]*v1.StoredEvent, len(seqs))
		for i, s := range seqs {
			out[i] = &v1.StoredEvent{Seq: s}
		}
		return out
	}
	seqsOf := func(in []*v1.StoredEvent) []uint64 {
		out := make([]uint64, len(in))
		for i, se := range in {
			out[i] = se.Seq
		}
		return out
	}

	const (
		int64Max  = uint64(math.MaxInt64)
		int64High = uint64(math.MaxInt64) + 1
		uint64Max = uint64(math.MaxUint64)
	)

	cases := []struct {
		name  string
		in    []*v1.StoredEvent
		mode  cacheReadTruncateMode
		bound uint64
		limit int
		want  []uint64
	}{
		{
			name:  "newest_contiguous",
			in:    mk(1, 2, 3, 4, 5),
			mode:  cacheReadTruncateNewest,
			limit: 3,
			want:  []uint64{3, 4, 5},
		},
		{
			name:  "newest_gap_truncates_to_contiguous_suffix",
			in:    mk(1, 2, 100, 101, 102),
			mode:  cacheReadTruncateNewest,
			limit: 128,
			want:  []uint64{100, 101, 102},
		},
		{
			name:  "newest_unsorted_dups_and_zero_seq_normalized",
			in:    mk(0, 102, 100, 101, 101, 5),
			mode:  cacheReadTruncateNewest,
			limit: 128,
			want:  []uint64{100, 101, 102},
		},
		{
			name:  "newest_crosses_int64_max_and_uint64_max",
			in:    mk(1, int64Max-1, int64Max, int64High, int64High+1),
			mode:  cacheReadTruncateNewest,
			limit: 10,
			want:  []uint64{int64Max - 1, int64Max, int64High, int64High + 1},
		},
		{
			name:  "newest_ends_at_uint64_max",
			in:    mk(uint64Max-2, uint64Max-1, uint64Max),
			mode:  cacheReadTruncateNewest,
			limit: 10,
			want:  []uint64{uint64Max - 2, uint64Max - 1, uint64Max},
		},
		{
			name:  "after_contiguous_from_zero",
			in:    mk(1, 2, 3, 4),
			mode:  cacheReadTruncateAfter,
			bound: 0,
			limit: 2,
			want:  []uint64{1, 2},
		},
		{
			name:  "after_gap_right_at_bound_returns_empty",
			in:    mk(5, 6, 7),
			mode:  cacheReadTruncateAfter,
			bound: 0,
			limit: 10,
			want:  []uint64{},
		},
		{
			name:  "after_gap_mid_page_truncates",
			in:    mk(1, 2, 3, 10, 11),
			mode:  cacheReadTruncateAfter,
			bound: 0,
			limit: 10,
			want:  []uint64{1, 2, 3},
		},
		{
			name:  "after_crosses_int64_max",
			in:    mk(int64Max-1, int64Max, int64High, int64High+1),
			mode:  cacheReadTruncateAfter,
			bound: int64Max,
			limit: 10,
			want:  []uint64{int64High, int64High + 1},
		},
		{
			name:  "after_at_uint64_max_returns_empty_without_overflow",
			in:    mk(1, 2, uint64Max),
			mode:  cacheReadTruncateAfter,
			bound: uint64Max,
			limit: 10,
			want:  []uint64{},
		},
		{
			name:  "after_reaches_uint64_max_without_overflow",
			in:    mk(uint64Max-2, uint64Max-1, uint64Max),
			mode:  cacheReadTruncateAfter,
			bound: uint64Max - 2,
			limit: 10,
			want:  []uint64{uint64Max - 1, uint64Max},
		},
		{
			name:  "before_contiguous_suffix",
			in:    mk(1, 2, 7, 8, 9),
			mode:  cacheReadTruncateBefore,
			bound: 10,
			limit: 10,
			want:  []uint64{7, 8, 9},
		},
		{
			name:  "before_gap_at_bound_minus_one_returns_empty",
			in:    mk(1, 2, 7, 8),
			mode:  cacheReadTruncateBefore,
			bound: 10,
			limit: 10,
			want:  []uint64{},
		},
		{
			name:  "before_crosses_int64_max",
			in:    mk(int64Max-2, int64Max-1, int64Max, int64High),
			mode:  cacheReadTruncateBefore,
			bound: int64High,
			limit: 2,
			want:  []uint64{int64Max - 1, int64Max},
		},
		{
			name:  "before_bound_one_or_zero_returns_empty",
			in:    mk(1, 2, 3),
			mode:  cacheReadTruncateBefore,
			bound: 1,
			limit: 10,
			want:  []uint64{},
		},
		{
			name:  "before_at_uint64_max",
			in:    mk(uint64Max-3, uint64Max-2, uint64Max-1, uint64Max),
			mode:  cacheReadTruncateBefore,
			bound: uint64Max,
			limit: 2,
			want:  []uint64{uint64Max - 2, uint64Max - 1},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := seqsOf(truncateCachedWireEvents(tc.in, tc.mode, tc.bound, tc.limit))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func setupG10SyncEngine(t testing.TB, structured bool) (*Engine, *testrelay.Fixture, int64) {
	t.Helper()
	const nowMs = int64(10_000)
	fx := testrelay.New(t, nowMs)
	e := NewEngine()
	fx.Bootstrap(dispatchEngine(e), nowMs)
	e.secEngine.SetAuthToken("tok-g10", nowMs+7*86_400_000)
	ids, fs := seedEntropy(16)
	_, startRes := e.HandleEvent(&corev1.Event{
		NowMs:      nowMs,
		MonoMs:     nowMs,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{
				Kind:            corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START,
				StructuredCache: structured,
			},
		}}},
	})
	leg := testrelay.FindOpenStreamLeg(startRes.Effects)
	if leg == 0 {
		t.Fatal("expected OpenStreamEffect on START")
	}
	_, readyRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: nowMs + 10,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: leg, ServerTimeMs: nowMs + 10},
		}}},
	})
	ops := testrelay.FindRefreshOps(readyRes.Effects)
	res := deliverRefreshRelay(e, nowMs+20, ops, nil, nil, nil, nil)
	fx.Pump(dispatchEngine(e), nowMs+20, res.Effects)
	return e, fx, nowMs + 100
}

func TestStructuredCacheWriteEffectsAndTransitionalParity(t *testing.T) {
	for _, structured := range []bool{true, false} {
		name := "legacy_transitional"
		if structured {
			name = "structured_g10"
		}
		t.Run(name, func(t *testing.T) {
			e, fx, nowMs := setupG10SyncEngine(t, structured)
			mWire := fx.MachineWire(fx.M1, true, nowMs, &v1.MachineMeta{
				Hostname:        "devbox",
				ProtocolVersion: PeerVersion,
			})
			sWire := fx.SessionWire("s-ok", fx.M1, 2, nowMs, 0, &v1.Session{
				Id:    "s-ok",
				Cwd:   "/repo",
				Agent: v1.Agent_AGENT_CODEX,
			}, nil)
			// Corrupt session on trusted machine -> OpenFailed -> KeepOwner.
			sBad := &v1.RemoteSession{
				SessionId: "s-bad",
				MachineId: fx.M1,
				Meta:      &v1.Envelope{Header: []byte{0xff, 0xff}},
			}

			var collected []*corev1.Effect
			pushFrame := func(sf *v1.ServerFrame, ts int64) {
				raw, err := proto.Marshal(sf)
				if err != nil {
					t.Fatal(err)
				}
				_, r := e.HandleEvent(&corev1.Event{
					NowMs:  ts,
					MonoMs: ts,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
						StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: e.legID, RawServerFrame: raw},
					}}},
				})
				collected = append(collected, fx.Pump(dispatchEngine(e), ts+1, r.Effects)...)
			}
			pushFrame(&v1.ServerFrame{Kind: &v1.ServerFrame_MachineUpdated{MachineUpdated: &v1.MachineUpdated{Machine: mWire}}}, nowMs+10)
			pushFrame(&v1.ServerFrame{Kind: &v1.ServerFrame_SessionUpdated{SessionUpdated: &v1.SessionUpdated{Session: sWire}}}, nowMs+20)
			pushFrame(&v1.ServerFrame{Kind: &v1.ServerFrame_SessionUpdated{SessionUpdated: &v1.SessionUpdated{Session: sBad}}}, nowMs+30)

			// Watch s-ok and deliver events via EventsAppended to trigger WriteStoredEvents.
			_, wRes := e.HandleEvent(&corev1.Event{
				NowMs:  nowMs + 40,
				MonoMs: nowMs + 40,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
					SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-ok", Watched: true},
				}}},
			})
			collected = append(collected, wRes.Effects...)
			var cacheOp uint64
			for _, ef := range wRes.Effects {
				if cr := ef.GetStorage().GetCacheRead().GetEvents(); cr != nil {
					cacheOp = cr.OpId
				}
			}
			_, emptyRes := e.HandleEvent(&corev1.Event{
				NowMs:  nowMs + 45,
				MonoMs: nowMs + 45,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
					CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s-ok"},
				}}},
			})
			collected = append(collected, emptyRes.Effects...)

			ev1 := fx.StoredEventWire("s-ok", 1, &v1.Event{Seq: 1, SessionId: "s-ok", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hi"}}})
			ev2 := fx.StoredEventWire("s-ok", 2, &v1.Event{Seq: 2, SessionId: "s-ok", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "yo"}}})
			pushFrame(&v1.ServerFrame{Kind: &v1.ServerFrame_EventsAppended{EventsAppended: &v1.EventsAppended{
				SessionId: "s-ok",
				Events:    []*v1.StoredEvent{ev1, ev2},
			}}}, nowMs+50)

			var (
				gotPutMachine, gotRawMachine     int
				gotPutSession, gotRawSession     int
				gotKeepOwner, gotRawKeepOwner    int
				gotEventRows, gotLegacyRawEvents int
			)
			for _, ef := range collected {
				cw := ef.GetStorage().GetCacheWrite()
				if cw == nil {
					continue
				}
				switch k := cw.Kind.(type) {
				case *corev1.CacheWriteEffect_PutMachine:
					gotPutMachine++
					if k.PutMachine.MachineId != fx.M1 || len(k.PutMachine.Raw) == 0 {
						t.Fatalf("bad PutMachine: %+v", k.PutMachine)
					}
				case *corev1.CacheWriteEffect_RawWriteMachine:
					gotRawMachine++
				case *corev1.CacheWriteEffect_PutSession:
					gotPutSession++
					if k.PutSession.SessionId != "s-ok" || k.PutSession.MachineId != fx.M1 || len(k.PutSession.Raw) == 0 {
						t.Fatalf("bad PutSession: %+v", k.PutSession)
					}
				case *corev1.CacheWriteEffect_RawWriteSession:
					gotRawSession++
				case *corev1.CacheWriteEffect_KeepOwner:
					gotKeepOwner++
					if k.KeepOwner.SessionId != "s-bad" || k.KeepOwner.MachineId != fx.M1 {
						t.Fatalf("bad KeepOwner: %+v", k.KeepOwner)
					}
				case *corev1.CacheWriteEffect_RawKeepSessionOwner:
					gotRawKeepOwner++
				case *corev1.CacheWriteEffect_WriteStoredEvents:
					if len(k.WriteStoredEvents.Rows) > 0 {
						gotEventRows += len(k.WriteStoredEvents.Rows)
						if k.WriteStoredEvents.Rows[0].Seq != 1 || k.WriteStoredEvents.Rows[1].Seq != 2 {
							t.Fatalf("unexpected row seqs: %+v", k.WriteStoredEvents.Rows)
						}
					}
					gotLegacyRawEvents += len(k.WriteStoredEvents.RawEvents)
				}
			}

			if structured {
				if gotPutMachine != 1 || gotRawMachine != 0 {
					t.Fatalf("machine writes: put=%d raw=%d", gotPutMachine, gotRawMachine)
				}
				if gotPutSession != 1 || gotRawSession != 0 {
					t.Fatalf("session writes: put=%d raw=%d", gotPutSession, gotRawSession)
				}
				if gotKeepOwner != 1 || gotRawKeepOwner != 0 {
					t.Fatalf("keep owner writes: structured=%d raw=%d", gotKeepOwner, gotRawKeepOwner)
				}
				if gotEventRows != 2 || gotLegacyRawEvents != 0 {
					t.Fatalf("event writes: rows=%d raw=%d", gotEventRows, gotLegacyRawEvents)
				}
			} else {
				if gotRawMachine != 1 || gotPutMachine != 0 {
					t.Fatalf("legacy machine writes: raw=%d put=%d", gotRawMachine, gotPutMachine)
				}
				if gotRawSession != 1 || gotPutSession != 0 {
					t.Fatalf("legacy session writes: raw=%d put=%d", gotRawSession, gotPutSession)
				}
				if gotRawKeepOwner != 1 || gotKeepOwner != 0 {
					t.Fatalf("legacy keep owner writes: raw=%d structured=%d", gotRawKeepOwner, gotKeepOwner)
				}
				if gotLegacyRawEvents != 2 || gotEventRows != 0 {
					t.Fatalf("legacy event writes: raw=%d rows=%d", gotLegacyRawEvents, gotEventRows)
				}
			}
		})
	}
}

func TestSessionWatchEmitsSetSessionOpenTransitions(t *testing.T) {
	e, _, nowMs := setupG10SyncEngine(t, true)

	collectOpen := func(res StepResult) []bool {
		var out []bool
		for _, ef := range res.Effects {
			if so := ef.GetStorage().GetCacheWrite().GetSetSessionOpen(); so != nil && so.SessionId == "s-open" {
				out = append(out, so.Open)
			}
		}
		return out
	}

	watch := func(watched bool, ts int64) StepResult {
		_, r := e.HandleEvent(&corev1.Event{
			NowMs:  ts,
			MonoMs: ts,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-open", Watched: watched},
			}}},
		})
		return r
	}

	if got := collectOpen(watch(true, nowMs+1)); !slices.Equal(got, []bool{true}) {
		t.Fatalf("first watch(true): got %v, want [true]", got)
	}
	if got := collectOpen(watch(true, nowMs+2)); len(got) != 0 {
		t.Fatalf("duplicate watch(true) must not re-emit: got %v", got)
	}
	if got := collectOpen(watch(false, nowMs+3)); !slices.Equal(got, []bool{false}) {
		t.Fatalf("watch(false): got %v, want [false]", got)
	}
	if got := collectOpen(watch(false, nowMs+4)); len(got) != 0 {
		t.Fatalf("duplicate watch(false) must not re-emit: got %v", got)
	}
}

func TestSetSessionOpenReleasedOnStopLogoutAndRemove(t *testing.T) {
	e, _, nowMs := setupG10SyncEngine(t, true)

	type openEv struct {
		sid  string
		open bool
	}
	collect := func(effs []*corev1.Effect) []openEv {
		var out []openEv
		for _, ef := range effs {
			if so := ef.GetStorage().GetCacheWrite().GetSetSessionOpen(); so != nil {
				out = append(out, openEv{sid: so.SessionId, open: so.Open})
			}
		}
		return out
	}

	for i, sid := range []string{"s-b", "s-a"} {
		_, r := e.HandleEvent(&corev1.Event{
			NowMs:  nowMs + int64(i+1),
			MonoMs: nowMs + int64(i+1),
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
			}}},
		})
		if got := collect(r.Effects); !slices.Equal(got, []openEv{{sid, true}}) {
			t.Fatalf("watch(%s): got %+v", sid, got)
		}
	}

	// STOP must release all open sessions in deterministic sorted order.
	_, stopRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: nowMs + 10,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	wantClose := []openEv{{"s-a", false}, {"s-b", false}}
	if got := collect(stopRes.Effects); !slices.Equal(got, wantClose) {
		t.Fatalf("STOP open-session release: got %+v, want %+v", got, wantClose)
	}

	// Re-START while sessions are still watched re-asserts SetSessionOpen(true).
	_, restartRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 20,
		MonoMs: nowMs + 20,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START, StructuredCache: true},
		}}},
	})
	wantReopen := []openEv{{"s-a", true}, {"s-b", true}}
	if got := collect(restartRes.Effects); !slices.Equal(got, wantReopen) {
		t.Fatalf("START re-open: got %+v, want %+v", got, wantReopen)
	}

	// Removing a watched session releases its open pin immediately.
	rmRes := e.Run(func(ctx *StepContext) {
		e.removeSession(ctx, "s-a", true)
	})
	if got := collect(rmRes.Effects); !slices.Equal(got, []openEv{{"s-a", false}}) {
		t.Fatalf("removeSession(s-a): got %+v, want [{s-a false}]", got)
	}

	// StopAllForLogout releases remaining open pins and clears watchedSessions.
	logoutRes := e.Run(func(ctx *StepContext) {
		e.StopAllForLogout(ctx)
	})
	if got := collect(logoutRes.Effects); !slices.Equal(got, []openEv{{"s-b", false}}) {
		t.Fatalf("StopAllForLogout: got %+v, want [{s-b false}]", got)
	}
	if len(e.watchedSessions) != 0 {
		t.Fatalf("expected watchedSessions cleared on StopAllForLogout, got %v", e.watchedSessions)
	}
}

func TestCoreCacheGapTruncationBeforeDecrypt(t *testing.T) {
	e, fx, nowMs := setupG10SyncEngine(t, true)

	// Seed session s-gap with ServerLastSeq = 102.
	sWire := fx.SessionWire("s-gap", fx.M1, 102, nowMs, 0, &v1.Session{
		Id:    "s-gap",
		Cwd:   "/repo",
		Agent: v1.Agent_AGENT_CODEX,
	}, nil)
	rawFrame, _ := proto.Marshal(&v1.ServerFrame{Kind: &v1.ServerFrame_SessionUpdated{SessionUpdated: &v1.SessionUpdated{Session: sWire}}})
	_, r := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 1,
		MonoMs: nowMs + 1,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: e.legID, RawServerFrame: rawFrame},
		}}},
	})
	fx.Pump(dispatchEngine(e), nowMs+2, r.Effects)

	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 5,
		MonoMs: nowMs + 5,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-gap", Watched: true},
		}}},
	})
	var newestOp uint64
	for _, ef := range watchRes.Effects {
		if cr := ef.GetStorage().GetCacheRead().GetEvents(); cr != nil && cr.Newest {
			newestOp = cr.OpId
		}
	}
	if newestOp == 0 {
		t.Fatal("expected CacheReadEvents(newest=true)")
	}

	// Shell returns untruncated rows across a gap: [1, 2, 100, 101, 102] plus snapshot at 99.
	// Deliberately place broken envelopes on seq=1 and seq=2: if Core failed to truncate before
	// decryption, decryption would fail and drop the cache.
	bad1 := &v1.StoredEvent{Seq: 1, Envelope: &v1.Envelope{Header: []byte{0xff}}}
	bad2 := &v1.StoredEvent{Seq: 2, Envelope: &v1.Envelope{Header: []byte{0xff}}}
	ev100 := fx.StoredEventWire("s-gap", 100, &v1.Event{Seq: 100, SessionId: "s-gap", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "m100"}}})
	ev101 := fx.StoredEventWire("s-gap", 101, &v1.Event{Seq: 101, SessionId: "s-gap", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "m101"}}})
	ev102 := fx.StoredEventWire("s-gap", 102, &v1.Event{Seq: 102, SessionId: "s-gap", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "m102"}}})
	snap99 := fx.SessionSnapshotWire("s-gap", &v1.SessionHistorySnapshot{ThroughSeq: 99})
	rawSnap, _ := proto.Marshal(snap99)

	_, loadRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: nowMs + 10,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:        newestOp,
				SessionId:   "s-gap",
				RawEvents:   testrelay.MustRawSlice([]*v1.StoredEvent{bad1, bad2, ev100, ev101, ev102}),
				RawSnapshot: rawSnap,
			},
		}}},
	})
	fx.Pump(dispatchEngine(e), nowMs+11, loadRes.Effects)

	buf := e.Buffer("s-gap")
	if buf == nil || !buf.IsLoaded() || buf.WindowStartSeq() != 100 || buf.WindowEndSeq() != 102 {
		t.Fatalf("expected contiguous [100..102] anchored at 99 without decrypting [1,2], got loaded=%v window=[%d..%d]",
			buf != nil && buf.IsLoaded(), buf.WindowStartSeq(), buf.WindowEndSeq())
	}

	// Upward pagination (before_seq=100): shell returns untruncated [1, 2, 97, 98, 99].
	// Broken envelopes on [1, 2] prove Core truncates to [97, 98, 99] before decryption.
	e.Run(func(ctx *StepContext) {
		e.startLoadEarlierEvents(ctx, "s-gap")
	})
	earlierOp := buf.activeEarlierCacheOpID
	if earlierOp == 0 {
		t.Fatal("expected activeEarlierCacheOpID")
	}
	ev97 := fx.StoredEventWire("s-gap", 97, &v1.Event{Seq: 97, SessionId: "s-gap", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "m97"}}})
	ev98 := fx.StoredEventWire("s-gap", 98, &v1.Event{Seq: 98, SessionId: "s-gap", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "m98"}}})
	ev99 := fx.StoredEventWire("s-gap", 99, &v1.Event{Seq: 99, SessionId: "s-gap", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "m99"}}})

	_, earlierRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 20,
		MonoMs: nowMs + 20,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      earlierOp,
				SessionId: "s-gap",
				RawEvents: testrelay.MustRawSlice([]*v1.StoredEvent{bad1, bad2, ev97, ev98, ev99}),
			},
		}}},
	})
	fx.Pump(dispatchEngine(e), nowMs+21, earlierRes.Effects)
	if buf.WindowStartSeq() != 97 || buf.WindowEndSeq() != 102 {
		t.Fatalf("expected upward pagination to prepend [97..99], got window=[%d..%d]", buf.WindowStartSeq(), buf.WindowEndSeq())
	}
}

func BenchmarkCacheOpenLargeSession1024(b *testing.B) {
	const totalEvents = 1024
	const sid = "s-bench-open"
	const nowMs = int64(50_000)

	fx := testrelay.New(b, nowMs)
	sWire := fx.SessionWire(sid, fx.M1, totalEvents, nowMs, 0, &v1.Session{
		Id:    sid,
		Cwd:   "/repo",
		Agent: v1.Agent_AGENT_CODEX,
	}, nil)
	rawSessFrame, _ := proto.Marshal(&v1.ServerFrame{Kind: &v1.ServerFrame_SessionUpdated{SessionUpdated: &v1.SessionUpdated{Session: sWire}}})

	rawAll := make([][]byte, totalEvents)
	for i := 0; i < totalEvents; i++ {
		seq := uint64(i + 1)
		ev := fx.StoredEventWire(sid, seq, &v1.Event{
			Seq:       seq,
			SessionId: sid,
			Kind:      &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "cached event payload text"}},
		})
		rawAll[i], _ = proto.Marshal(ev)
	}

	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		b.StopTimer()
		e := NewEngine()
		fx.Bootstrap(dispatchEngine(e), nowMs)
		e.secEngine.SetAuthToken("tok-bench", nowMs+7*86_400_000)
		ids, fs := seedEntropy(16)
		_, startRes := e.HandleEvent(&corev1.Event{
			NowMs: nowMs, MonoMs: nowMs, RandomIds: ids, UnitFloats: fs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START, StructuredCache: true},
			}}},
		})
		leg := testrelay.FindOpenStreamLeg(startRes.Effects)
		e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 1, MonoMs: nowMs + 1,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
				StreamReady: &corev1.StreamReadyEvent{LegId: leg, ServerTimeMs: nowMs + 1},
			}}},
		})
		_, sr := e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 2, MonoMs: nowMs + 2,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
				StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: leg, RawServerFrame: rawSessFrame},
			}}},
		})
		fx.Pump(dispatchEngine(e), nowMs+3, sr.Effects)
		b.StartTimer()

		_, res := e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 10, MonoMs: nowMs + 10,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
			}}},
		})
		effs := res.Effects
		for len(effs) > 0 {
			var next []*corev1.Effect
			for _, ef := range effs {
				if cr := ef.GetStorage().GetCacheRead().GetEvents(); cr != nil {
					var page [][]byte
					capN := int(cr.Limit)
					if capN <= 0 {
						capN = int(CacheEventPageSize)
					}
					if cr.Newest {
						start := max(0, len(rawAll)-capN)
						page = rawAll[start:]
					} else {
						start := int(cr.AfterSeq)
						if start < len(rawAll) {
							end := min(len(rawAll), start+capN)
							page = rawAll[start:end]
						}
					}
					_, lr := e.HandleEvent(&corev1.Event{
						NowMs: nowMs + 11, MonoMs: nowMs + 11,
						Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
							CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cr.OpId, SessionId: sid, RawEvents: page},
						}}},
					})
					next = append(next, lr.Effects...)
				}
			}
			effs = next
		}
		if buf := e.Buffer(sid); buf == nil || !buf.IsLoaded() || len(buf.events) != totalEvents {
			b.Fatalf("expected %d loaded events, got loaded=%v count=%d", totalEvents, buf != nil && buf.IsLoaded(), len(buf.events))
		}
	}
}

func BenchmarkCacheWriteBatch200(b *testing.B) {
	const batchSize = 200
	const sid = "s-bench-write"
	const nowMs = int64(50_000)

	fx := testrelay.New(b, nowMs)
	sWire := fx.SessionWire(sid, fx.M1, batchSize, nowMs, 0, &v1.Session{
		Id:    sid,
		Cwd:   "/repo",
		Agent: v1.Agent_AGENT_CODEX,
	}, nil)
	rawSessFrame, _ := proto.Marshal(&v1.ServerFrame{Kind: &v1.ServerFrame_SessionUpdated{SessionUpdated: &v1.SessionUpdated{Session: sWire}}})

	events := make([]*v1.StoredEvent, batchSize)
	for i := 0; i < batchSize; i++ {
		seq := uint64(i + 1)
		events[i] = fx.StoredEventWire(sid, seq, &v1.Event{
			Seq:       seq,
			SessionId: sid,
			Kind:      &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "streamed event payload text"}},
		})
	}
	rawAppendFrame, _ := proto.Marshal(&v1.ServerFrame{
		Kind: &v1.ServerFrame_EventsAppended{EventsAppended: &v1.EventsAppended{SessionId: sid, Events: events}},
	})

	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		b.StopTimer()
		e := NewEngine()
		fx.Bootstrap(dispatchEngine(e), nowMs)
		e.secEngine.SetAuthToken("tok-bench", nowMs+7*86_400_000)
		ids, fs := seedEntropy(16)
		_, startRes := e.HandleEvent(&corev1.Event{
			NowMs: nowMs, MonoMs: nowMs, RandomIds: ids, UnitFloats: fs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START, StructuredCache: true},
			}}},
		})
		leg := testrelay.FindOpenStreamLeg(startRes.Effects)
		e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 1, MonoMs: nowMs + 1,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
				StreamReady: &corev1.StreamReadyEvent{LegId: leg, ServerTimeMs: nowMs + 1},
			}}},
		})
		_, sr := e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 2, MonoMs: nowMs + 2,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
				StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: leg, RawServerFrame: rawSessFrame},
			}}},
		})
		fx.Pump(dispatchEngine(e), nowMs+3, sr.Effects)
		_, wr := e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 4, MonoMs: nowMs + 4,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true},
			}}},
		})
		var cacheOp uint64
		for _, ef := range wr.Effects {
			if cr := ef.GetStorage().GetCacheRead().GetEvents(); cr != nil {
				cacheOp = cr.OpId
			}
		}
		e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 5, MonoMs: nowMs + 5,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
				CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: sid},
			}}},
		})
		b.StartTimer()

		_, ar := e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 10, MonoMs: nowMs + 10,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
				StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: leg, RawServerFrame: rawAppendFrame},
			}}},
		})
		var written int
		for _, ef := range ar.Effects {
			if w := ef.GetStorage().GetCacheWrite().GetWriteStoredEvents(); w != nil {
				written += len(w.Rows) + len(w.RawEvents)
			}
		}
		if written != batchSize {
			b.Fatalf("expected %d cached event writes, got %d", batchSize, written)
		}
	}
}
