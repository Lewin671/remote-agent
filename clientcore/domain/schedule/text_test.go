package schedule

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/text"
)

func TestReasonTextMappings(t *testing.T) {
	cases := []struct {
		name        string
		reason      string
		wantCompact string
		wantFull    string
		wantArgName string
		wantArgVal  string
	}{
		{
			name:        "background_timeout",
			reason:      "background_timeout",
			wantCompact: text.KeyScheduleBackgroundTimeoutCompact,
			wantFull:    text.KeyScheduleBackgroundTimeout,
		},
		{
			name:        "daemon_restarted_during_dispatch",
			reason:      "daemon_restarted_during_dispatch",
			wantCompact: text.KeyScheduleDeliveryBeforeTheComputerRestartedCouldNotBeConfirmed,
			wantFull:    text.KeyScheduleDeliveryBeforeTheComputerRestartedCouldNotBeConfirmed,
		},
		{
			name:        "legacy_restart_dispatching",
			reason:      "restart_dispatching",
			wantCompact: text.KeyScheduleDeliveryBeforeTheComputerRestartedCouldNotBeConfirmed,
			wantFull:    text.KeyScheduleDeliveryBeforeTheComputerRestartedCouldNotBeConfirmed,
		},
		{
			name:        "message_submission_unconfirmed",
			reason:      "message_submission_unconfirmed",
			wantCompact: text.KeyScheduleMessageSubmissionUnconfirmed,
			wantFull:    text.KeyScheduleMessageSubmissionUnconfirmed,
		},
		{
			name:        "no_upcoming_calendar_occurrence",
			reason:      "no_upcoming_calendar_occurrence",
			wantCompact: text.KeyScheduleNoUpcomingCalendarOccurrence,
			wantFull:    text.KeyScheduleNoUpcomingCalendarOccurrence,
		},
		{
			name:        "source_turn_interrupted",
			reason:      "source_turn_interrupted",
			wantCompact: text.KeyScheduleSourceTurnInterrupted,
			wantFull:    text.KeyScheduleSourceTurnInterrupted,
		},
		{
			name:        "source_exited_before_turn_end",
			reason:      "source_exited_before_turn_end",
			wantCompact: text.KeyScheduleSourceExitedBeforeTurnEnd,
			wantFull:    text.KeyScheduleSourceExitedBeforeTurnEnd,
		},
		{
			name:        "could_not_start_session_exact",
			reason:      "could_not_start_session",
			wantCompact: text.KeyScheduleCouldNotStartSessionCompact,
			wantFull:    text.KeyScheduleCouldNotStartSession,
		},
		{
			name:        "could_not_start_session_with_internal_error",
			reason:      "could_not_start_session: stat /missing/dir: no such file or directory",
			wantCompact: text.KeyScheduleCouldNotStartSessionCompact,
			wantFull:    text.KeyScheduleCouldNotStartSession,
		},
		{
			name:        "could_not_persist_dispatch_result",
			reason:      "could_not_persist_dispatch_result",
			wantCompact: text.KeyScheduleCouldNotPersistExecutionCompact,
			wantFull:    text.KeyScheduleCouldNotPersistExecution,
		},
		{
			name:        "could_not_persist_execution",
			reason:      "could_not_persist_execution",
			wantCompact: text.KeyScheduleCouldNotPersistExecutionCompact,
			wantFull:    text.KeyScheduleCouldNotPersistExecution,
		},
		{
			name:        "agent_disabled_known_cli",
			reason:      "agent_disabled:claude",
			wantCompact: text.KeyScheduleAgentDisabledReason,
			wantFull:    text.KeyScheduleAgentDisabledReason,
			wantArgName: "agent",
			wantArgVal:  "Claude Code",
		},
		{
			name:        "agent_disabled_agy_short_id",
			reason:      "agent_disabled:agy",
			wantCompact: text.KeyScheduleAgentDisabledReason,
			wantFull:    text.KeyScheduleAgentDisabledReason,
			wantArgName: "agent",
			wantArgVal:  "Antigravity",
		},
		{
			name:        "agent_disabled_agy_alias",
			reason:      "agent_disabled:antigravity",
			wantCompact: text.KeyScheduleAgentDisabledReason,
			wantFull:    text.KeyScheduleAgentDisabledReason,
			wantArgName: "agent",
			wantArgVal:  "Antigravity",
		},
		{
			name:        "agent_disabled_unknown_slug",
			reason:      "agent_disabled:custom-cli",
			wantCompact: text.KeyScheduleAgentDisabledReason,
			wantFull:    text.KeyScheduleAgentDisabledReason,
			wantArgName: "agent",
			wantArgVal:  "custom-cli",
		},
		{
			name:        "agent_disabled_empty_slug",
			reason:      "agent_disabled:",
			wantCompact: text.KeyScheduleAgentDisabledReason,
			wantFull:    text.KeyScheduleAgentDisabledReason,
			wantArgName: "agent",
			wantArgVal:  "CLI",
		},
		{
			name:        "until_reached",
			reason:      "until_reached",
			wantCompact: text.KeyScheduleUntilReached,
			wantFull:    text.KeyScheduleUntilReached,
		},
		{
			name:        "run_limit_reached",
			reason:      "run_limit_reached",
			wantCompact: text.KeyScheduleRunLimitReached,
			wantFull:    text.KeyScheduleRunLimitReached,
		},
		{
			name:        "task_completed_before_manual_dispatch",
			reason:      "task_completed_before_manual_dispatch",
			wantCompact: text.KeyScheduleTaskEndedBeforeManualDispatch,
			wantFull:    text.KeyScheduleTaskEndedBeforeManualDispatch,
		},
		{
			name:        "task_cancelled_before_manual_dispatch",
			reason:      "task_cancelled_before_manual_dispatch",
			wantCompact: text.KeyScheduleTaskEndedBeforeManualDispatch,
			wantFull:    text.KeyScheduleTaskEndedBeforeManualDispatch,
		},
		{
			name:        "task_failed_before_manual_dispatch",
			reason:      "task_failed_before_manual_dispatch",
			wantCompact: text.KeyScheduleTaskStoppedBeforeManualDispatch,
			wantFull:    text.KeyScheduleTaskStoppedBeforeManualDispatch,
		},
		{
			name:        "queued_event_recording_failed",
			reason:      "message queued, but event recording failed; do not send another copy",
			wantCompact: text.KeyScheduleQueuedEventRecordingFailed,
			wantFull:    text.KeyScheduleQueuedEventRecordingFailed,
		},
		{
			name:        "unknown_future_daemon_reason_still_falls_back",
			reason:      "unexpected_future_code",
			wantCompact: text.KeyScheduleReasonReturnedByTheComputer,
			wantFull:    text.KeyScheduleReasonReturnedByTheComputer,
			wantArgName: "value",
			wantArgVal:  "unexpected_future_code",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []struct {
				label   string
				compact bool
				wantKey string
			}{
				{"compact", true, tc.wantCompact},
				{"full", false, tc.wantFull},
			} {
				got := ReasonText(tc.reason, mode.compact)
				if got == nil || got.GetKey() != mode.wantKey {
					t.Fatalf("%s ReasonText(%q, %v) key = %q, want %q", mode.label, tc.reason, mode.compact, got.GetKey(), mode.wantKey)
				}
				if tc.wantArgName != "" {
					if len(got.GetArgs()) != 1 || got.GetArgs()[0].GetName() != tc.wantArgName || got.GetArgs()[0].GetStrValue() != tc.wantArgVal {
						t.Fatalf("%s ReasonText(%q, %v) args = %+v, want %s=%q", mode.label, tc.reason, mode.compact, got.GetArgs(), tc.wantArgName, tc.wantArgVal)
					}
				} else if len(got.GetArgs()) != 0 {
					t.Fatalf("%s ReasonText(%q, %v) unexpected args = %+v", mode.label, tc.reason, mode.compact, got.GetArgs())
				}
			}
		})
	}
}
