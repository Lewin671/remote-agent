package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/schedules"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

func TestRPCCompletionEvidence(t *testing.T) {
	if err := rpcErr(outcome.FinalError(errNotFound)); connect.CodeOf(err) != connect.CodeNotFound || !outcome.IsFinalError(err) {
		t.Fatalf("completion erased diagnostic: %v", err)
	}

	for _, err := range []error{errNotFound, errForkBusy, errHeldChanged, agent.ErrUnsupported} {
		if outcome.IsFinalError(rpcErr(err)) {
			t.Errorf("diagnostic sentinel manufactured completion: %v", err)
		}
	}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, agent.ErrDeliveryUnconfirmed, errors.New("unconfirmed storage failure"), connect.NewError(connect.CodeAborted, errors.New("unconfirmed execution"))} {
		if outcome.IsFinalError(rpcErr(err)) {
			t.Errorf("unconfirmed operation became final: %v", err)
		}
	}
	// The execution owner can retain a final failure independently of its code.
	for _, code := range []connect.Code{connect.CodeUnknown, connect.CodeCanceled, connect.CodeDeadlineExceeded} {
		err := rpcErr(outcome.FinalError(connect.NewError(code, errors.New("settled backend result"))))
		if !outcome.IsFinalError(err) || connect.CodeOf(err) != code {
			t.Fatal(err)
		}
	}
}

func TestBackendValidationAndWriteEvidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REMOTE_AGENT_HOME", dir)
	d := New(dir, Config{})
	h := &handler{d: d}
	_, createErr := h.CreateSession(context.Background(), connect.NewRequest(&pb.CreateSessionRequest{}))
	_, settingsErr := d.settingsStore.UpdateSettings(&pb.DaemonSettings{ImageUploadQuotaBytes: 1})
	_, scheduleErr := h.Schedule(context.Background(), connect.NewRequest(&pb.ScheduleRequest{Operation: "create", SpecJson: []byte("{")}))
	_, uploadErr := newUploads(t.TempDir()).Begin(&pb.BeginBlobWriteRequest{TransferId: "invalid"}, "local")
	renameErr := (&session{}).renameUsing(strings.Repeat("x", renameMax+1), func(*meta, string) error { t.Fatal("validation reached storage"); return nil })
	for name, err := range map[string]error{"create": createErr, "settings": settingsErr, "schedule": scheduleErr, "upload": uploadErr, "rename": renameErr, "capacity": inputCapacityError()} {
		if err == nil || !outcome.IsFinalError(err) {
			t.Errorf("%s lost settled validation: %v", name, err)
		}
	}
}

func TestDomainErrorRPCMapping(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		code  connect.Code
		final bool
	}{
		{"schedule_invalid", &schedules.DomainError{Kind: schedules.ErrorKindInvalidArgument, Err: errors.New("bad")}, connect.CodeInvalidArgument, false},
		{"schedule_not_found", &schedules.DomainError{Kind: schedules.ErrorKindNotFound, Err: errors.New("missing")}, connect.CodeNotFound, false},
		{"schedule_denied_final", outcome.FinalError(&schedules.DomainError{Kind: schedules.ErrorKindPermissionDenied, Err: errors.New("denied")}), connect.CodePermissionDenied, true},
		{"schedule_precond_final", outcome.FinalError(&schedules.DomainError{Kind: schedules.ErrorKindFailedPrecondition, Err: errors.New("precond")}), connect.CodeFailedPrecondition, true},
		{"schedule_aborted_final", outcome.FinalError(&schedules.DomainError{Kind: schedules.ErrorKindAborted, Err: errors.New("conflict")}), connect.CodeAborted, true},
		{"schedule_quota_final", outcome.FinalError(&schedules.DomainError{Kind: schedules.ErrorKindResourceExhausted, Err: errors.New("limit")}), connect.CodeResourceExhausted, true},
		{"schedule_unavail", &schedules.DomainError{Kind: schedules.ErrorKindUnavailable, Err: schedules.ErrModeObservationUnavailable}, connect.CodeUnavailable, false},
		{"notify_limit", schedules.ErrNotifyLimitReached, connect.CodeResourceExhausted, false},
		{"settings_last_agent", outcome.FinalError(settings.ErrCannotDisableLastAgent), connect.CodeFailedPrecondition, true},
		{"settings_invalid", outcome.FinalError(&settings.InvalidArgumentError{Err: errors.New("bad setting")}), connect.CodeInvalidArgument, true},
		{"invalid_hook", &invalidHookPayloadError{err: errors.New("bad json")}, connect.CodeInvalidArgument, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapped := rpcErr(tc.err)
			if connect.CodeOf(mapped) != tc.code {
				t.Fatalf("rpcErr(%v) code = %v, want %v", tc.err, connect.CodeOf(mapped), tc.code)
			}
			if outcome.IsFinalError(mapped) != tc.final {
				t.Fatalf("rpcErr(%v) final = %v, want %v", tc.err, outcome.IsFinalError(mapped), tc.final)
			}
		})
	}
	if mapped := rpcErr(schedules.ErrNotifyLimitReached); !errors.Is(mapped, schedules.ErrNotifyLimitReached) {
		t.Fatalf("rpcErr lost ErrNotifyLimitReached identity: %v", mapped)
	}
	if mapped := rpcErr(outcome.FinalError(settings.ErrCannotDisableLastAgent)); !errors.Is(mapped, settings.ErrCannotDisableLastAgent) {
		t.Fatalf("rpcErr lost ErrCannotDisableLastAgent identity: %v", mapped)
	}
}
