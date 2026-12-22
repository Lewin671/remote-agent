// Package schedulemcp is the session's remote_agent MCP over stdio: daemon
// schedules, notify_user and send_file. It supplies tool schemas only: no
// server instructions or prompts.
package schedulemcp

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ListInput struct {
	TaskID string `json:"task_id,omitempty" jsonschema:"Only this task, with its full run history"`
}
type IDInput struct {
	TaskID string `json:"task_id"`
}
type NotifyInput struct {
	Text string `json:"text" jsonschema:"Required notification body, up to 200 characters"`
}
type SendFileInput struct {
	Path string `json:"path" jsonschema:"The file to send: an absolute path, or one relative to this session's working directory"`
}

// sendFileNote travels with every send_file success, so the model does not
// tell the user the file has arrived.
const sendFileNote = "The file is now in this conversation. The user downloads it from a Remote Agent client while this computer is online; success does not mean they have downloaded it."

const sendFileDescription = "Offer one local file for download in the user's Remote Agent clients, only when the user explicitly asks for that file to be sent or viewed on their phone. Never send files proactively or just to report results. path must resolve to a regular file in the project, this session's uploads or system temporary directory; credential and key folders are refused. Zip directories first. Maximum 100 MiB per file, 6 files per turn. A snapshot stays on this computer until the session ends; downloading requires this computer online. Success means offered, not downloaded."

var errBadTaskResponse = errors.New("invalid daemon task response")

const createDescription = "Save a message that Remote Agent sends to an agent at a later time: once (at), or every day or chosen weekdays at a local time (time + timezone). It starts a fresh conversation in this project, or continues this one with session=current. Use it only when the work must start at a future time. To hand work to a new session now, do not schedule it: run `\"$RA_EXE\" session create --agent claude|codex|agy --cwd DIR --title TITLE --prompt -` in the shell with the instructions on stdin. That opens an ordinary conversation in the user's list; always name --agent, since it defaults to codex. Scheduled tasks survive CLI exit and daemon restart, but this computer must be on to run them. New conversations use this session's CLI, directory and exact standard permissions; sessions in plan mode or with custom permissions cannot create tasks. During a scheduled run you cannot create, change or run tasks. Only a successful result means the task was saved; creating the same unfinished task again returns the existing one, so retrying after a connection error is safe. If the user edits, runs or resumes the task from a client or the command line, it becomes theirs and is read-only here."

const listDescription = "List only the scheduled tasks this session created through these tools, with status, next run time and last run; pass task_id for one task with its run history. An empty list does not mean no tasks exist: the result's scope_note says where the others are managed. Tasks the user has taken over show mcp_read_only=true and only their title, status and next run time."

const updateDescription = "Change a scheduled task: pass only what should change. paused=true pauses future runs and paused=false resumes them; editing a paused task leaves it paused. Setting at makes it run once, setting time makes it repeat. Title and notify can change during a run; anything else must wait for the active run to end."

// listScopeNote travels with every schedule_list result. The MCP sees only the
// bound session's own tasks, so a bare empty list reads as "no tasks exist".
const listScopeNote = "Only tasks this session created through this MCP are listed, not every scheduled task on this computer. Tasks created by the user, by other sessions or with the remote-agent command are not visible here; the user sees and manages them in a Remote Agent client or with `remote-agent schedule list`. If the task you are looking for is not listed, say it is outside this list rather than concluding it does not exist."

// Antigravity defers MCP tools by default; this vendor metadata exposes
// Remote Agent's own tools directly without altering other clients or permissions.
var antigravityAlwaysLoad = mcp.Meta{"antigravity/alwaysLoad": true}

// New binds "current" to the Remote Agent session that launched this MCP.
// The MCP is merely a client; all persistence and timing belong to the daemon.
func New(client remoteagentv1connect.LocalServiceClient, sessionID, version string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "remote-agent", Version: version}, nil)
	var readyOnce sync.Once
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if err == nil && method == "tools/list" && client != nil && sessionID != "" {
				readyOnce.Do(func() {
					// Notify the daemon once the host CLI has fetched the tool schemas.
					rctx, cancel := context.WithTimeout(ctx, time.Second)
					defer cancel()
					q := connect.NewRequest(&pb.ScheduleRequest{Operation: "mcp_ready", SessionId: sessionID})
					q.Header().Set(schedule.MCPScopeHeader, sessionID)
					_, _ = client.Schedule(rctx, q)
				})
			}
			return res, err
		}
	})
	send := func(ctx context.Context, q *pb.ScheduleRequest, spec, out any) error {
		q.SessionId = sessionID
		if spec != nil {
			b, err := json.Marshal(spec)
			if err != nil {
				return err
			}
			q.SpecJson = b
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		req := connect.NewRequest(q)
		req.Header().Set(schedule.MCPScopeHeader, sessionID)
		res, err := client.Schedule(ctx, req)
		if err != nil {
			// Keep tool errors concise. Never log requests, messages or environment.
			var ce *connect.Error
			if errors.As(err, &ce) {
				return errors.New(ce.Message())
			}
			return errors.New("cannot reach the Remote Agent daemon")
		}
		if err = json.Unmarshal(res.Msg.ResultJson, out); err != nil {
			return errBadTaskResponse
		}
		return nil
	}
	call := func(ctx context.Context, op, id string, spec any) (*mcp.CallToolResult, map[string]any, error) {
		var result map[string]any
		err := send(ctx, &pb.ScheduleRequest{Operation: op, TaskId: id}, spec, &result)
		return nil, result, err
	}
	mcp.AddTool(server, &mcp.Tool{Name: "schedule_create", Description: createDescription, Meta: antigravityAlwaysLoad}, func(ctx context.Context, _ *mcp.CallToolRequest, in CreateInput) (*mcp.CallToolResult, map[string]any, error) {
		spec, err := in.spec()
		if err != nil {
			return nil, nil, err
		}
		return call(ctx, "create", "", &spec)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "schedule_list", Description: listDescription, Meta: antigravityAlwaysLoad}, func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, map[string]any, error) {
		_, result, err := call(ctx, "list", in.TaskID, nil)
		if err != nil {
			return nil, nil, err
		}
		if in.TaskID == "" {
			keepLastRunOnly(result)
		}
		result["scope_note"] = listScopeNote
		return nil, result, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "schedule_update", Description: updateDescription, Meta: antigravityAlwaysLoad}, func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateInput) (*mcp.CallToolResult, map[string]any, error) {
		// The revision each step starts from makes a concurrent edit fail
		// instead of being overwritten.
		var result map[string]any
		task := &schedule.Task{}
		step := func(op string, spec any, pause bool) error {
			var raw json.RawMessage
			if err := send(ctx, &pb.ScheduleRequest{Operation: op, TaskId: in.TaskID, ExpectedRevision: task.Revision, Pause: pause}, spec, &raw); err != nil {
				return err
			}
			task, result = &schedule.Task{}, nil
			if json.Unmarshal(raw, task) != nil || json.Unmarshal(raw, &result) != nil {
				return errBadTaskResponse
			}
			return nil
		}
		if err := step("get", nil, false); err != nil {
			return nil, nil, err
		}
		spec, changed, err := in.edit(task.Spec)
		if err != nil {
			return nil, nil, err
		}
		pause, resume := in.Paused != nil && *in.Paused, in.Paused != nil && !*in.Paused
		if changed {
			err = step("update", &spec, pause)
		} else if pause {
			err = step("pause", nil, false)
		}
		if err != nil {
			return nil, nil, err
		}
		// A task that has ended goes through too, for the daemon's refusal.
		if resume && slices.Contains([]string{"paused", "failed", "uncertain", "completed", "cancelled"}, task.Status) {
			if err := step("resume", nil, false); err != nil {
				if changed {
					return nil, nil, fmt.Errorf("the changes were saved, but the task was not resumed: %w", err)
				}
				return nil, nil, err
			}
		}
		return nil, result, nil
	})
	for _, item := range []struct{ op, description string }{
		{"run", "Run a task once now as an extra trial, with its usual conversation target. Waits behind an active run and does not change the plan. A stopped repeating task must be resumed first (schedule_update with paused=false); a failed one-time task can be run again directly."},
		{"cancel", "Cancel a task's future runs for good, keeping its history. Does not interrupt or withdraw a message already sent. To stop only for a while, use schedule_update with paused=true."},
	} {
		mcp.AddTool(server, &mcp.Tool{Name: "schedule_" + item.op, Description: item.description, Meta: antigravityAlwaysLoad}, func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, map[string]any, error) {
			return call(ctx, item.op, in.TaskID, nil)
		})
	}
	mcp.AddTool(server, &mcp.Tool{Name: "notify_user", Description: "Notify the user of a result worth their attention during this scheduled task turn. Ordinary turn-end notifications are suppressed for scheduled turns. Only available in a bound scheduled turn, at most 3 times per run. text is required (up to 200 characters). The notification title is always the dispatch-time task name and cannot be overridden. Success means the notification was durably recorded for delivery, not that the user has received it.", Meta: antigravityAlwaysLoad}, func(ctx context.Context, _ *mcp.CallToolRequest, in NotifyInput) (*mcp.CallToolResult, map[string]any, error) {
		return call(ctx, "notify_user", "", in)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "send_file", Description: sendFileDescription, Meta: antigravityAlwaysLoad}, func(ctx context.Context, _ *mcp.CallToolRequest, in SendFileInput) (*mcp.CallToolResult, map[string]any, error) {
		// Copying up to 100 MiB with its hash can take a while on a slow disk.
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		req := connect.NewRequest(&pb.SendFileRequest{SessionId: sessionID, Path: in.Path})
		req.Header().Set(schedule.MCPScopeHeader, sessionID)
		res, err := client.SendFile(ctx, req)
		if err != nil {
			var ce *connect.Error
			if errors.As(err, &ce) {
				return nil, nil, errors.New(ce.Message())
			}
			return nil, nil, errors.New("cannot reach the Remote Agent daemon")
		}
		f := res.Msg.File
		return nil, map[string]any{
			"status": "offered", "file_id": f.GetFileId(), "name": f.GetName(), "size_bytes": f.GetSizeBytes(),
			"sha256": hex.EncodeToString(f.GetSha256()), "note": sendFileNote,
		}, nil
	})
	return server
}

// keepLastRunOnly drops the run histories, up to 100 entries each, from a list
// of every task.
func keepLastRunOnly(result map[string]any) {
	tasks, _ := result["tasks"].([]any)
	for _, item := range tasks {
		task, _ := item.(map[string]any)
		if runs, _ := task["runs"].([]any); len(runs) > 0 {
			task["last_run"] = runs[len(runs)-1]
		}
		delete(task, "runs")
	}
}
