package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// meta is the persisted description of a session, session.json.
type meta struct {
	InputConversations   map[string]string `json:"input_conversations,omitempty"`
	ExpectedConversation string            `json:"expected_conversation,omitempty"`
	BackgroundIdleSeq    uint64            `json:"background_idle_seq,omitempty"`
	BackgroundPossible   *bool             `json:"background_possible,omitempty"`
	RolloutOffsets       map[string]int64  `json:"rollout_offsets,omitempty"`
	TaskCLIClosed        bool              `json:"task_cli_closed,omitempty"`
	// Cause of the latest exit; TaskCLIClosed also fences resumed CLI lifetimes.
	ScheduledClosed bool `json:"scheduled_closed,omitempty"`
	IdleClosed      bool `json:"idle_closed,omitempty"`
	// Creation provenance, set once by createByContext for a new task session.
	// Resuming a session never replaces these IDs, including after human takeover.
	ScheduledRunID  string `json:"scheduled_run_id,omitempty"`
	ScheduledTaskID string `json:"scheduled_task_id,omitempty"`
	TaskOwned       bool   `json:"task_owned,omitempty"`
	ID              string `json:"id"`
	// Agent is the CLI; sessions from before Claude Code support have none
	// and run Codex.
	Agent     pb.Agent  `json:"agent,omitempty"`
	Cwd       string    `json:"cwd"`
	Tmux      string    `json:"tmux"`
	Args      []string  `json:"args,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// CodexSessionID is the CLI's own session ID, and RolloutPath its
	// transcript; the names date from when only Codex was supported.
	CodexSessionID string `json:"codex_session_id,omitempty"`
	RolloutPath    string `json:"rollout_path,omitempty"`
	Exited         bool   `json:"exited,omitempty"`
	// Title is the title the user gave the session; without one the
	// title comes from the first message.
	Title string `json:"title,omitempty"`
	// NoFullAccess: the CLI would not switch this session to full access,
	// as Claude Code started without bypass allowed.
	NoFullAccess bool `json:"no_full_access,omitempty"`
	// StandardContext: a Claude Code session held to the standard context
	// window; its environment says so to the CLI, also when resumed.
	StandardContext bool `json:"standard_context,omitempty"`
	// Shell: the session's CLI starts through the user's login shell, so
	// its environment comes from the shell's configuration rather than
	// from a copy the daemon keeps (client-created sessions).
	Shell bool `json:"shell,omitempty"`
	// ForkedFrom is the session this one was forked from, and ForkedSeq
	// the seq of its SessionForked event, after the source's history.
	ForkedFrom string `json:"forked_from,omitempty"`
	ForkedSeq  uint64 `json:"forked_seq,omitempty"`
	// Starting: the session is being created and its CLI may not have
	// started yet; a restart that finds no tmux session undoes it.
	Starting   bool `json:"starting,omitempty"`
	MCPPending bool `json:"mcp_pending,omitempty"`
	// Orchestrator records the Planner/Executor selection for an Antigravity
	// Orchestrator session so resume and session info reflect it.
	Orchestrator *pb.OrchestratorSelection `json:"orchestrator,omitempty"`
}

func loadMeta(dir string) (*meta, error) {
	b, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil {
		return nil, err
	}
	m := &meta{}
	if err := json.Unmarshal(b, m); err != nil {
		return nil, err
	}
	return m, nil
}

// save writes session.json atomically.
func (m *meta) save(dir string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileSync(filepath.Join(dir, "session.json"), append(b, '\n'))
}
