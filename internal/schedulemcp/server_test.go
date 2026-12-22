package schedulemcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type backend struct {
	remoteagentv1connect.UnimplementedLocalServiceHandler
	requests   chan *pb.ScheduleRequest
	scope      string
	readyCount int
	readyScope string
}

func (b *backend) Schedule(_ context.Context, q *connect.Request[pb.ScheduleRequest]) (*connect.Response[pb.ScheduleResponse], error) {
	scope := q.Header().Get(schedule.MCPScopeHeader)
	if q.Msg.Operation == "mcp_ready" {
		b.readyCount++
		b.readyScope = scope
		return connect.NewResponse(&pb.ScheduleResponse{ResultJson: []byte(`{}`)}), nil
	}
	b.scope = scope
	b.requests <- q.Msg
	return connect.NewResponse(&pb.ScheduleResponse{ResultJson: []byte(`{"id":"created","status":"scheduled"}`)}), nil
}

func TestToolDiscoveryAndCreate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &backend{requests: make(chan *pb.ScheduleRequest, 3)}
	mux := http.NewServeMux()
	mux.Handle(remoteagentv1connect.NewLocalServiceHandler(b))
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()
	server := New(remoteagentv1connect.NewLocalServiceClient(httpServer.Client(), httpServer.URL), "bound-session", "test")
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if cs.InitializeResult().Instructions != "" {
		t.Fatal("injected session instructions")
	}
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if got := strings.Join(names, " "); got != "notify_user schedule_cancel schedule_create schedule_list schedule_run schedule_update send_file" {
		t.Fatalf("tools: %s", got)
	}
	if b.readyCount != 1 || b.readyScope != "bound-session" {
		t.Fatalf("mcp_ready after tools/list: count=%d scope=%q", b.readyCount, b.readyScope)
	}
	for _, tool := range list.Tools {
		if tool.Name == "schedule_create" {
			raw, _ := json.Marshal(tool.InputSchema)
			var schema struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			if len(schema.Properties) != 12 || strings.Join(schema.Required, " ") != "title message" {
				t.Fatalf("schedule_create parameters: %s", raw)
			}
		}
		if tool.Name == "notify_user" {
			raw, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			var schema struct {
				Properties map[string]any `json:"properties"`
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			if len(schema.Properties) != 1 || schema.Properties["text"] == nil {
				t.Fatalf("unexpected notify schema: %s", raw)
			}
		}
	}
	bad, callErr := cs.CallTool(ctx, &mcp.CallToolParams{Name: "notify_user", Arguments: map[string]any{"text": "result", "title": "Agent title"}})
	if callErr == nil && !bad.IsError {
		t.Fatal("MCP accepted removed title parameter")
	}
	if len(b.requests) != 0 {
		t.Fatal("invalid MCP input reached daemon")
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "schedule_create", Arguments: map[string]any{"title": "check", "message": "continue", "at": "2026-12-23T09:00:00+08:00", "session": "current"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %+v %v", res, err)
	}
	q := <-b.requests
	if b.scope != "bound-session" {
		t.Fatalf("missing MCP scope header: %q", b.scope)
	}
	if q.SessionId != "bound-session" || q.Operation != "create" || string(q.SpecJson) != `{"title":"check","message":"continue","trigger":{"type":"at","at":"2026-12-23T01:00:00Z"},"target":{"type":"resume_session","session":"current"}}` {
		t.Fatalf("not bound: %+v", q)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "schedule_cancel", Arguments: map[string]any{"task_id": "created"}})
	if err != nil || res.IsError {
		t.Fatalf("cancel %+v %v", res, err)
	}
	q = <-b.requests
	if q.Operation != "cancel" || q.TaskId != "created" {
		t.Fatal("wrong cancel")
	}
	// The list is scoped to this session; its result must say so, or an empty
	// list reads as "no tasks exist". Other operations carry no such note.
	if note, _ := res.StructuredContent.(map[string]any)["scope_note"]; note != nil {
		t.Fatalf("scope note on a non-list result: %v", note)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "schedule_list", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("list %+v %v", res, err)
	}
	if q = <-b.requests; q.Operation != "list" {
		t.Fatalf("wrong list: %+v", q)
	}
	if note, _ := res.StructuredContent.(map[string]any)["scope_note"].(string); note != listScopeNote {
		t.Fatalf("list result lacks the scope note: %+v", res.StructuredContent)
	}
}

type sendBackend struct {
	remoteagentv1connect.UnimplementedLocalServiceHandler
	scope string
	req   *pb.SendFileRequest
	fail  bool
}

func (b *sendBackend) SendFile(_ context.Context, q *connect.Request[pb.SendFileRequest]) (*connect.Response[pb.SendFileResponse], error) {
	b.scope, b.req = q.Header().Get(schedule.MCPScopeHeader), q.Msg
	if b.fail {
		return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("at most 6 files can be sent in one turn"))
	}
	return connect.NewResponse(&pb.SendFileResponse{File: &pb.SharedFile{FileId: strings.Repeat("ab", 16), Name: "report.pdf", SizeBytes: 12, Sha256: []byte{0xde, 0xad}}}), nil
}

// send_file is a thin client: it binds the session, says what success means
// and passes the daemon's refusal on as a tool error.
func TestSendFile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &sendBackend{}
	mux := http.NewServeMux()
	mux.Handle(remoteagentv1connect.NewLocalServiceHandler(b))
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()
	server := New(remoteagentv1connect.NewLocalServiceClient(httpServer.Client(), httpServer.URL), "bound-session", "test")
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Meta["antigravity/alwaysLoad"] != true {
			t.Fatalf("%s is hidden behind Antigravity's deferred discovery", tool.Name)
		}
		// A read-only hint could let a CLI skip asking in its ask mode.
		if tool.Name == "send_file" && tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
			t.Fatal("send_file claims to be read-only")
		}
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "send_file", Arguments: map[string]any{"path": "out/report.pdf"}})
	if err != nil || res.IsError {
		t.Fatalf("send_file: %+v %v", res, err)
	}
	if b.scope != "bound-session" || b.req.SessionId != "bound-session" || b.req.Path != "out/report.pdf" {
		t.Fatalf("not bound: %q %+v", b.scope, b.req)
	}
	out := res.StructuredContent.(map[string]any)
	if out["file_id"] != strings.Repeat("ab", 16) || out["status"] != "offered" || out["sha256"] != "dead" || out["note"] != sendFileNote {
		t.Fatalf("result: %+v", out)
	}
	// The CLIs record the text content; the daemon finds the ID there.
	if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, `"file_id":"`+strings.Repeat("ab", 16)+`"`) {
		t.Fatalf("text content: %s", text)
	}
	b.fail = true
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "send_file", Arguments: map[string]any{"path": "x"}})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "at most 6 files") {
		t.Fatalf("refusal: %+v %v", res, err)
	}
}

// The list of every task carries only each one's latest run.
func TestKeepLastRunOnly(t *testing.T) {
	var got map[string]any
	if err := json.Unmarshal([]byte(`{"tasks":[{"id":"a","runs":[{"id":"r1"},{"id":"r2"}]},{"id":"b"}]}`), &got); err != nil {
		t.Fatal(err)
	}
	keepLastRunOnly(got)
	if b, _ := json.Marshal(got); string(b) != `{"tasks":[{"id":"a","last_run":{"id":"r2"}},{"id":"b"}]}` {
		t.Fatalf("list: %s", b)
	}
}
