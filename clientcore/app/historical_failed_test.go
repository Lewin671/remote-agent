package app

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestHistoricalFailedInputsAreDismissedAfterLatestUserMessage(t *testing.T) {
	ui := screens.NewSessionUIState()
	snap := world.SessionSnapshot{
		Found: true,
		Projection: &projection.State{Inputs: []*projection.InputProjection{
			{RequestId: "old-failed", Status: v1.InputStatus_INPUT_STATUS_FAILED, LastSeq: 10},
			{RequestId: "new-failed", Status: v1.InputStatus_INPUT_STATUS_FAILED, LastSeq: 30},
		}},
		Events: []*v1.Event{
			{Seq: 20, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "successful turn"}}},
		},
	}
	reconcileSessionSnapshot(snap, ui)
	if !ui.DismissedInputIDs["old-failed"] {
		t.Fatal("failed input before the latest successful message was not dismissed")
	}
	if ui.DismissedInputIDs["new-failed"] {
		t.Fatal("failed input after the latest successful message was dismissed")
	}
}
