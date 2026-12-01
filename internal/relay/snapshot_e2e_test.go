package relay_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/remoteclient"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/sessionproj"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestLongSessionSnapshotUploadOfflineColdOpenAndPaginationE2E(t *testing.T) {
	var reqMu sync.Mutex
	var getEventsReqs []*pb.GetEventsRequest

	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/remoteagent.v1.ClientService/GetEvents" && r.Body != nil {
				raw, err := io.ReadAll(r.Body)
				if err == nil {
					r.Body = io.NopCloser(bytes.NewReader(raw))
					var req pb.GetEventsRequest
					if proto.Unmarshal(raw, &req) == nil {
						reqMu.Lock()
						getEventsReqs = append(getEventsReqs, proto.CloneOf(&req))
						reqMu.Unlock()
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	})

	const sid = "long-session-1200"
	l := e.backend.add(t, sid)
	e.backend.mu.Lock()
	e.backend.titles[sid] = "Long Snapshot Session"
	e.backend.mu.Unlock()

	fullEvents := make([]*pb.Event, 0, 1200)
	baseSec := int64(1_760_000_000)
	for seq := uint64(1); seq <= 1200; seq++ {
		ts := &timestamppb.Timestamp{Seconds: baseSec + int64(seq)}
		var ev *pb.Event
		switch seq {
		case 1:
			ev = &pb.Event{
				Kind: &pb.Event_SessionForked{
					SessionForked: &pb.SessionForked{
						SourceSessionId: "src-parent-1",
						SourceTitle:     "Parent Title " + marker,
					},
				},
			}
		case 2:
			ev = &pb.Event{
				Kind: &pb.Event_SettingsChanged{
					SettingsChanged: &pb.SettingsChanged{
						Mode:  pb.ApprovalMode_APPROVAL_MODE_AUTO,
						Model: "claude-opus-4-6",
					},
				},
			}
		default:
			switch seq % 20 {
			case 1:
				ev = &pb.Event{
					Origin: &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_CLIENT, RequestId: fmt.Sprintf("req-%d", seq)},
					Kind: &pb.Event_InputState{
						InputState: &pb.InputState{
							RequestId: fmt.Sprintf("req-%d", seq),
							Status:    pb.InputStatus_INPUT_STATUS_QUEUED,
							Stage:     pb.InputStage_INPUT_STAGE_WAITING,
							Text:      fmt.Sprintf("user prompt %d %s", seq, marker),
						},
					},
				}
			case 2:
				ev = &pb.Event{
					Origin: &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_CLIENT, RequestId: fmt.Sprintf("req-%d", seq-1)},
					Kind: &pb.Event_UserMessage{
						UserMessage: &pb.UserMessage{Text: fmt.Sprintf("user prompt %d %s", seq-1, marker)},
					},
				}
			case 5:
				callID := fmt.Sprintf("call-%d", seq)
				ev = &pb.Event{
					Kind: &pb.Event_ToolStarted{
						ToolStarted: &pb.ToolStarted{
							CallId:   callID,
							Kind:     pb.ToolKind_TOOL_KIND_COMMAND,
							ItemType: "Bash",
							Title:    "run test " + marker,
						},
					},
				}
			case 6:
				apID := fmt.Sprintf("ap-%d", seq)
				ev = &pb.Event{
					Kind: &pb.Event_ApprovalRequested{
						ApprovalRequested: &pb.ApprovalRequested{
							ApprovalId: apID,
							ToolName:   "Bash",
							Command:    "go test ./... #" + marker,
						},
					},
				}
			case 7:
				if seq < 1180 {
					apID := fmt.Sprintf("ap-%d", seq-1)
					ev = &pb.Event{
						Kind: &pb.Event_ApprovalResolved{
							ApprovalResolved: &pb.ApprovalResolved{
								ApprovalId: apID,
								Decision:   pb.ApprovalDecision_APPROVAL_DECISION_ALLOW,
							},
						},
					}
				} else {
					// Keep final approval pending at seq=1186!
					ev = &pb.Event{
						Kind: &pb.Event_Reasoning{
							Reasoning: &pb.Reasoning{Text: "waiting on approval " + marker},
						},
					}
				}
			case 9:
				if seq < 1180 {
					callID := fmt.Sprintf("call-%d", seq-4)
					ev = &pb.Event{
						Kind: &pb.Event_ToolCall{
							ToolCall: &pb.ToolCall{
								CallId:   callID,
								Kind:     pb.ToolKind_TOOL_KIND_COMMAND,
								ItemType: "Bash",
								Title:    "run test " + marker,
								Status:   "completed",
							},
						},
					}
				} else {
					ev = &pb.Event{
						Kind: &pb.Event_PlanProposed{
							PlanProposed: &pb.PlanProposed{
								Text: "## Final Plan\n- Step 1 " + marker,
							},
						},
					}
				}
			case 14:
				ev = &pb.Event{
					Kind: &pb.Event_TokenUsage{
						TokenUsage: &pb.TokenUsage{
							InputTokens:     int64(seq * 100),
							OutputTokens:    int64(seq * 25),
							LastTotalTokens: int64(seq * 125),
							ContextWindow:   200_000,
						},
					},
				}
			case 18:
				ev = &pb.Event{
					Kind: &pb.Event_AgentMessage{
						AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("reply at %d %s", seq, marker)},
					},
				}
			case 0:
				if seq < 1180 {
					ev = &pb.Event{
						Kind: &pb.Event_TurnEnded{
							TurnEnded: &pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_COMPLETED},
						},
					}
				} else {
					ev = &pb.Event{
						Kind: &pb.Event_AgentMessage{
							AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("still active %d %s", seq, marker)},
						},
					}
				}
			default:
				ev = &pb.Event{
					Kind: &pb.Event_AgentMessage{
						AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("chunk %d %s", seq, marker)},
					},
				}
			}
		}
		ev.Time = ts
		if err := l.Append(sid, []*pb.Event{ev}, "", 0); err != nil {
			t.Fatalf("append seq %d: %v", seq, err)
		}
		cloned := proto.CloneOf(ev)
		cloned.SessionId = sid
		cloned.Seq = seq
		fullEvents = append(fullEvents, cloned)
	}

	e.startRelay()
	ctx := context.Background()

	var sess remoteclient.Session
	waitFor(t, "1200 events and snapshot uploaded", func() bool {
		ss, err := e.client.Sessions(ctx)
		if err != nil {
			return false
		}
		for _, s := range ss {
			if s.ID == sid && s.LastSeq == 1200 {
				res, err := e.client.API().GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
					SessionId:       sid,
					AfterSeq:        1199,
					Limit:           10,
					IncludeSnapshot: true,
				}))
				if err == nil && res.Msg.SessionSnapshot != nil {
					sess = s
					return true
				}
			}
		}
		return false
	})

	// Take daemon completely OFFLINE before cold-open verification.
	e.stopRelay()
	e.dropStreams()

	// Verify zero plaintext leakage on the relay SQLite database (including session_snapshots table).
	dbBytes, err := os.ReadFile(e.dbPath)
	if err != nil {
		t.Fatalf("read db: %v", err)
	}
	if bytes.Contains(dbBytes, []byte(marker)) {
		t.Fatal("plaintext marker leaked into server SQLite database")
	}

	reqMu.Lock()
	getEventsReqs = nil
	reqMu.Unlock()

	// Cold-open tail fetch while daemon is offline: request tail 500 events + snapshot.
	tailRes, err := e.client.API().GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
		SessionId:       sid,
		AfterSeq:        700,
		Limit:           500,
		IncludeSnapshot: true,
	}))
	if err != nil {
		t.Fatalf("cold-open tail GetEvents: %v", err)
	}
	if !tailRes.Msg.HasEarlier {
		t.Fatal("expected has_earlier=true for after_seq=700")
	}
	if len(tailRes.Msg.Events) != 500 || tailRes.Msg.Events[0].Seq != 701 || tailRes.Msg.Events[499].Seq != 1200 {
		t.Fatalf("unexpected tail events count=%d", len(tailRes.Msg.Events))
	}
	if tailRes.Msg.SessionSnapshot == nil {
		t.Fatal("expected encrypted session_snapshot in cold-open response")
	}

	sh, err := devicesec.ParseHeader(tailRes.Msg.SessionSnapshot.SecurityHeader)
	if err != nil {
		t.Fatalf("ParseHeader(SessionSnapshot): %v", err)
	}
	if sh.Seq < 1000 || sh.Seq > 1200 {
		t.Fatalf("expected snapshot seq in [1000..1200], got %d", sh.Seq)
	}

	snap, err := e.client.OpenSnapshot(sess, tailRes.Msg.SessionSnapshot)
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}

	var tailOpened []*pb.Event
	for _, se := range tailRes.Msg.Events {
		ev, err := e.client.OpenEvent(sess, se)
		if err != nil {
			t.Fatalf("OpenEvent(%d): %v", se.Seq, err)
		}
		tailOpened = append(tailOpened, ev)
	}

	// Fold (snap.ThroughSeq+1 .. 1200] onto snapshot and verify exact state parity with folding 1..1200!
	var postSnap []*pb.Event
	for _, ev := range tailOpened {
		if ev.Seq > snap.ThroughSeq {
			postSnap = append(postSnap, ev)
		}
	}
	gotRed := sessionproj.FromSnapshot(sess.Info.GetAgent(), snap)
	gotRed.Append(postSnap)
	gotState := gotRed.Snapshot()
	fullRed := sessionproj.NewReducer(sess.Info.GetAgent())
	fullRed.Append(fullEvents)
	wantState := fullRed.Snapshot()
	if len(wantState.Approvals) != 1 || len(gotState.Approvals) != 1 {
		t.Fatalf("pending approvals mismatch: got=%d want=%d", len(gotState.Approvals), len(wantState.Approvals))
	}
	if gotState.ActivePlanMarkdown != wantState.ActivePlanMarkdown || !strings.Contains(gotState.ActivePlanMarkdown, "Final Plan") {
		t.Fatalf("active plan mismatch: got=%q want=%q", gotState.ActivePlanMarkdown, wantState.ActivePlanMarkdown)
	}
	if gotState.ForkSourceTitles["src-parent-1"] != "Parent Title "+marker {
		t.Fatalf("fork source title lost across snapshot: %v", gotState.ForkSourceTitles)
	}

	reqMu.Lock()
	for _, rq := range getEventsReqs {
		if rq.AfterSeq == 0 && rq.BeforeSeq == 0 {
			t.Fatalf("unexpected cold-open replay from after_seq=0: %+v", rq)
		}
	}
	reqMu.Unlock()

	// Upward pagination from seq=701 down to seq=1 in 200-event steps.
	wantRanges := [][2]uint64{
		{501, 700},
		{301, 500},
		{101, 300},
		{1, 100},
	}
	cursor := uint64(701)
	for i, rng := range wantRanges {
		pageRes, err := e.client.API().GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
			SessionId: sid,
			BeforeSeq: int64(cursor),
			Limit:     200,
		}))
		if err != nil {
			t.Fatalf("upward GetEvents step %d (before=%d): %v", i, cursor, err)
		}
		wantCount := int(rng[1] - rng[0] + 1)
		if len(pageRes.Msg.Events) != wantCount {
			t.Fatalf("step %d: got %d events, want %d", i, len(pageRes.Msg.Events), wantCount)
		}
		for j, se := range pageRes.Msg.Events {
			wantSeq := rng[0] + uint64(j)
			if se.Seq != wantSeq {
				t.Fatalf("step %d index %d: got seq %d, want %d", i, j, se.Seq, wantSeq)
			}
			if _, err := e.client.OpenEvent(sess, se); err != nil {
				t.Fatalf("step %d OpenEvent(%d): %v", i, se.Seq, err)
			}
		}
		wantHasEarlier := rng[0] > 1
		if pageRes.Msg.HasEarlier != wantHasEarlier {
			t.Fatalf("step %d: has_earlier=%v, want %v", i, pageRes.Msg.HasEarlier, wantHasEarlier)
		}
		cursor = rng[0]
	}

	// Restart daemon from cold process state and append 55 more events ending with TurnEnded:
	// exercises lazy local eventlog replay + turn-end snapshot refresh (delta >= 50).
	for seq := uint64(1201); seq <= 1255; seq++ {
		ts := &timestamppb.Timestamp{Seconds: baseSec + int64(seq)}
		var ev *pb.Event
		if seq == 1255 {
			ev = &pb.Event{Time: ts, Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_COMPLETED}}}
		} else {
			ev = &pb.Event{Time: ts, Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("post-restart %d", seq)}}}
		}
		if err := l.Append(sid, []*pb.Event{ev}, "", 0); err != nil {
			t.Fatalf("append post-restart %d: %v", seq, err)
		}
	}
	e.startRelay()
	waitFor(t, "snapshot refreshed to seq=1255 after daemon restart", func() bool {
		res, err := e.client.API().GetEvents(ctx, connect.NewRequest(&pb.GetEventsRequest{
			SessionId:       sid,
			AfterSeq:        1254,
			Limit:           10,
			IncludeSnapshot: true,
		}))
		if err != nil || res.Msg.SessionSnapshot == nil {
			return false
		}
		h, err := devicesec.ParseHeader(res.Msg.SessionSnapshot.SecurityHeader)
		return err == nil && h.Seq == 1255
	})
}
