package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"github.com/Lewin671/remote-agent/internal/schedulemcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func connectMCP(t *testing.T, h *harness) *mcp.ClientSession {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(remoteagentv1connect.NewLocalServiceHandler(&handler{d: h.d}))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	server := schedulemcp.New(remoteagentv1connect.NewLocalServiceClient(httpServer.Client(), httpServer.URL), h.s.meta.ID, "test")
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// Exercise the actual MCP adapter and HTTP handler: the tool saves a task,
// dispatch happens asynchronously, and get/list must not invite a duplicate
// run merely because its accepted message's notification failed.
func TestMCPTracksAcceptedScheduledInput(t *testing.T) {
	h := scopedHarness(t, "ask")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cs := connectMCP(t, h)
	call := func(name string, args map[string]any) *schedule.Task {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %+v %v", name, res, err)
		}
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return decodeScopedTask(t, b)
	}
	list := func(id string) *schedule.Task {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "schedule_list", Arguments: map[string]any{"task_id": id}})
		if err != nil || res.IsError {
			t.Fatalf("schedule_list: %+v %v", res, err)
		}
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Tasks []*schedule.Task `json:"tasks"`
		}
		if err := json.Unmarshal(b, &out); err != nil || len(out.Tasks) != 1 {
			t.Fatalf("schedule_list %s: %s %v", id, b, err)
		}
		return out.Tasks[0]
	}
	task := call("schedule_create", map[string]any{"title": "Check", "message": "Check deployment", "at": time.Now().Format(time.RFC3339), "session": "current"})
	h.s.log.Close()
	h.d.tickSchedules(time.Now().Add(time.Second))
	task = list(task.ID)
	if task.Active == nil || task.Status != "queued" || task.Active.Status != "queued" || !strings.Contains(task.Reason, "queued, but event recording failed") {
		t.Fatalf("MCP exposes accepted run as failure: %+v", task)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "schedule_run", Arguments: map[string]any{"task_id": task.ID}})
	if err != nil || res.IsError {
		t.Fatalf("MCP could not queue a separate manual request: %+v %v", res, err)
	}
	task = list(task.ID)
	if task.ManualRequest == nil || len(h.s.queue.Queue) != 1 || task.Dispatches != 1 {
		t.Fatal("MCP retry duplicated accepted input")
	}
}

// Pausing, moving and resuming through schedule_update: an edit must not start
// a paused task again, and an identical create must not add a second task.
func TestMCPUpdateKeepsPausedTaskPaused(t *testing.T) {
	h := scopedHarness(t, "ask")
	cs := connectMCP(t, h)
	call := func(name string, args map[string]any) *schedule.Task {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %+v %v", name, res, err)
		}
		b, _ := json.Marshal(res.StructuredContent)
		return decodeScopedTask(t, b)
	}
	daily := map[string]any{"title": "Check", "message": "Check deployment", "time": "08:00", "timezone": "UTC"}
	task := call("schedule_create", daily)
	if again := call("schedule_create", daily); again.ID != task.ID {
		t.Fatal("identical create added a second task")
	}
	// A refused edit leaves the task running as it was.
	if res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "schedule_update", Arguments: map[string]any{"task_id": task.ID, "paused": true, "time": "25:00"}}); err != nil || !res.IsError {
		t.Fatalf("a bad time was accepted: %+v %v", res, err)
	}
	if got := call("schedule_update", map[string]any{"task_id": task.ID, "title": "Check"}); got.Status != "scheduled" {
		t.Fatalf("a refused edit changed the task: %+v", got)
	}
	got := call("schedule_update", map[string]any{"task_id": task.ID, "paused": true, "time": "09:00"})
	if got.Status != "paused" || got.Spec.Trigger.Time != "09:00" {
		t.Fatalf("pause and move: %+v", got)
	}
	got = call("schedule_update", map[string]any{"task_id": task.ID, "time": "10:00"})
	if got.Status != "paused" || got.Reason != "user_paused" || got.Spec.Trigger.Time != "10:00" || got.Spec.Target.Mode != "ask" {
		t.Fatalf("editing a paused task: %+v", got)
	}
	got = call("schedule_update", map[string]any{"task_id": task.ID, "paused": false})
	if got.Status != "scheduled" || got.NextRunAt == nil || got.NextRunAt.UTC().Hour() != 10 {
		t.Fatalf("resume: %+v", got)
	}
	call("schedule_cancel", map[string]any{"task_id": task.ID})
	if res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "schedule_update", Arguments: map[string]any{"task_id": task.ID, "paused": false}}); err != nil || !res.IsError {
		t.Fatalf("resuming a cancelled task reported success: %+v %v", res, err)
	}
	if again := call("schedule_create", daily); again.ID == task.ID {
		t.Fatal("create returned a cancelled task")
	}
}
