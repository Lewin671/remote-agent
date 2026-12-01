package relay

import (
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// minRequestID is the shortest accepted request ID. Clients use 128
// random bits, 32 hex characters.
const minRequestID = 16

// commandCompletion preserves the raw decoded protobuf for v4 identity.
func (c *endpoint) commandCompletion(ctx context.Context, h devicesec.Header, plain []byte) (deviceauth.Completion, error) {
	cmd := &pb.Command{}
	original := plain
	plain, err := deviceauth.Unpack(h, plain)
	if err != nil || proto.Unmarshal(plain, cmd) != nil {
		return deviceauth.Undetermined(), devicesec.ErrInvalid
	}
	var res *pb.CommandResult
	category := deviceauth.Executed

	origin := &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_CLIENT, DeviceId: h.Sender, RequestId: h.Request}
	switch k := cmd.Kind.(type) {
	case *pb.Command_ResolveApproval:
		origin.ObservedEventSeq = k.ResolveApproval.ObservedEventSeq
	case *pb.Command_AnswerQuestion:
		origin.ObservedEventSeq = k.AnswerQuestion.ObservedEventSeq
	case *pb.Command_AnswerPlan:
		origin.ObservedEventSeq = k.AnswerPlan.ObservedEventSeq
		origin.ObservedScreenHash = k.AnswerPlan.ObservedScreenHash
	}

	callCtx := agent.WithOrigin(ctx, origin)
	cancel := func() {}
	callCtx, cancel = context.WithDeadline(callCtx, time.UnixMilli(int64(h.Deadline)))
	defer cancel()
	res, category = c.executeEvidence(callCtx, h.Session, cmd)
	if deadline, ok := callCtx.Deadline(); category == deviceauth.NoCategory || ok && !time.Now().Before(deadline) {
		return deviceauth.Undetermined(), deviceauth.ErrOutcomeUnknown
	}
	return finalizeCommandResult(h, original, res, category)
}

func (c *endpoint) probeEchoCompletion(h devicesec.Header, original []byte) (deviceauth.Completion, error) {
	out := &pb.CommandResult{}
	if h.Session != "" {
		out.ErrorCode = connect.CodeInvalidArgument.String()
		out.ErrorMessage = "a machine command must not name a session"
	} else {
		out.Kind = &pb.CommandResult_ProbeLatency{ProbeLatency: &pb.ProbeLatencyResponse{}}
	}
	return finalizeCommandResult(h, original, out, deviceauth.Executed)
}

func finalizeCommandResult(h devicesec.Header, original []byte, res *pb.CommandResult, category deviceauth.Category) (deviceauth.Completion, error) {
	switch category {
	case deviceauth.Rejected:
		res.Outcome = "rejected"
		if res.Reason == "" {
			res.Reason = "unsupported_command"
		}
		res.ResultAvailable = false
		res.Kind = nil
	case deviceauth.BusinessConflict:
		res.Outcome = "conflict"
		res.ConflictKind = "business"
		res.Reason = "completed"
		res.ResultAvailable = true
	default:
		res.Outcome = "executed"
		res.Reason = "completed"
		res.ResultAvailable = true
	}
	key, payload, err := deviceauth.RequestIdentity(h, original)
	if err != nil {
		return deviceauth.Undetermined(), err
	}
	res.RequestKeyHash, res.PayloadHash = key[:], payload[:]
	body, err := proto.Marshal(res)
	if err != nil {
		return deviceauth.Undetermined(), err
	}
	switch category {
	case deviceauth.Rejected:
		return deviceauth.FinalRejected(body), nil
	case deviceauth.BusinessConflict:
		return deviceauth.FinalBusinessConflict(body), nil
	default:
		return deviceauth.Final(body), nil
	}
}

func (c *endpoint) admissionNow() time.Time {
	if c != nil && c.admission != nil {
		return c.admission.now()
	}
	return time.Now()
}

func (c *endpoint) replyResult(route *callRoute, header devicesec.Header, raw bool, result []byte, err error) {
	fail := func(reason string) {
		route.reply(&pb.ForwardReply{CallId: route.callID, AttemptId: route.attemptID, Outcome: "unknown", Reason: reason, EntryFailure: true})
	}

	var proof *pb.CommandResult
	if err != nil {
		var ok bool
		proof, ok = deviceauth.CommandResult(result, err)
		if !ok {
			fail("authentication_failed")
			return
		}
		proof.ErrorMessage = err.Error()
		if proof.Outcome == "unknown" {
			proof.ErrorCode = "unknown_outcome"
			proof.ErrorMessage = err.Error()
		}
		switch proof.Reason {
		case "protocol_mismatch":
			proof.ErrorCode = "failed_precondition"
			proof.ErrorMessage = err.Error()
		case "member_removed":
			proof.ErrorCode = "permission_denied"
			proof.ErrorMessage = err.Error()
		case "invalid_body", "invalid_scope":
			proof.ErrorCode = "invalid_argument"
			proof.ErrorMessage = err.Error()
		case "unsupported_command":
			proof.ErrorCode = connect.CodeUnimplemented.String()
			proof.ErrorMessage = err.Error()
		case "busy":
			proof.ErrorCode = "resource_exhausted"
		}
		result, err = proto.Marshal(proof)
	} else {
		proof = &pb.CommandResult{}
		err = proto.Unmarshal(result, proof)
		if err == nil && proof.GetProbeLatency() != nil {
			pl := proof.GetProbeLatency()
			now := c.admissionNow()
			var processUs, queueUs int64
			if !route.receivedAt.IsZero() {
				processUs = max(int64(0), now.Sub(route.receivedAt).Microseconds())
				if !route.authStartAt.IsZero() {
					queueUs += max(int64(0), route.authStartAt.Sub(route.receivedAt).Microseconds())
				}
			}
			if !route.queuedAt.IsZero() && !route.grantedAt.IsZero() {
				queueUs += max(int64(0), route.grantedAt.Sub(route.queuedAt).Microseconds())
			}
			executeUs := max(int64(0), pl.ExecuteUs)
			if processUs < queueUs+executeUs {
				processUs = queueUs + executeUs
			}
			pl.ProcessUs = processUs
			pl.QueueUs = queueUs
			pl.ExecuteUs = executeUs
			result, err = proto.Marshal(proof)
		}
	}
	if err != nil {
		fail("result_encoding_failed")
		return
	}

	// Inflight read-only duplicates also use the uncompressed file-block path.
	raw = raw || proof.GetReadBlobChunk() != nil
	env, err := c.security.sealResult(&pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_COMMAND_RESULT, MachineId: c.acct.DeviceID, SessionId: header.Session, RequestId: header.Request, Sender: c.acct.DeviceID}, nil, result, raw)
	if err != nil {
		fail("result_authorization_failed")
		return
	}
	route.reply(&pb.ForwardReply{CallId: route.callID, AttemptId: route.attemptID, Result: env, Outcome: proof.Outcome, Reason: proof.Reason})

}

// execute runs a command on the session named in its sealed header.
func (c *endpoint) execute(ctx context.Context, sessionID string, cmd *pb.Command) *pb.CommandResult {
	result, _ := c.executeEvidence(ctx, sessionID, cmd)
	return result
}

func (c *endpoint) executeEvidence(ctx context.Context, sessionID string, cmd *pb.Command) (*pb.CommandResult, deviceauth.Category) {
	r := c.r
	l := r.backend.Local()
	out := &pb.CommandResult{}
	// on checks that a session command names the session its header binds
	// it to, in full, then runs it.
	on := func(id string, run func() error) error {
		if id != sessionID || !slices.Contains(r.backend.SessionIDs(), id) {
			return outcome.FinalError(connect.NewError(connect.CodeNotFound, errors.New("no such session")))
		}
		return run()
	}
	// machine runs a command for the machine; its header names no session.
	machine := func(run func() error) error {
		if sessionID != "" {
			return outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("a machine command must not name a session")))
		}
		return run()
	}
	var err error
	switch k := cmd.Kind.(type) {
	case *pb.Command_Send:
		err = on(k.Send.SessionId, func() error {
			return call(ctx, l.Send, k.Send, func(m *pb.SendResponse) { out.Kind = &pb.CommandResult_Send{Send: m} })
		})
	case *pb.Command_Interrupt:
		err = on(k.Interrupt.SessionId, func() error {
			return call(ctx, l.Interrupt, k.Interrupt, func(m *pb.InterruptResponse) { out.Kind = &pb.CommandResult_Interrupt{Interrupt: m} })
		})
	case *pb.Command_ResolveApproval:
		err = on(k.ResolveApproval.SessionId, func() error {
			return call(ctx, l.ResolveApproval, k.ResolveApproval, func(m *pb.ResolveApprovalResponse) {
				out.Kind = &pb.CommandResult_ResolveApproval{ResolveApproval: m}
			})
		})
	case *pb.Command_AnswerQuestion:
		err = on(k.AnswerQuestion.SessionId, func() error {
			return call(ctx, l.AnswerQuestion, k.AnswerQuestion, func(m *pb.AnswerQuestionResponse) {
				out.Kind = &pb.CommandResult_AnswerQuestion{AnswerQuestion: m}
			})
		})
	case *pb.Command_StopSession:
		err = on(k.StopSession.SessionId, func() error {
			return call(ctx, l.StopSession, k.StopSession, func(m *pb.StopSessionResponse) { out.Kind = &pb.CommandResult_StopSession{StopSession: m} })
		})
	case *pb.Command_CancelInput:
		err = on(k.CancelInput.SessionId, func() error {
			return call(ctx, l.CancelInput, k.CancelInput, func(m *pb.CancelInputResponse) { out.Kind = &pb.CommandResult_CancelInput{CancelInput: m} })
		})
	case *pb.Command_ResumeInput:
		err = on(k.ResumeInput.SessionId, func() error {
			return call(ctx, l.ResumeInput, k.ResumeInput, func(m *pb.ResumeInputResponse) { out.Kind = &pb.CommandResult_ResumeInput{ResumeInput: m} })
		})
	case *pb.Command_SetModel:
		err = on(k.SetModel.SessionId, func() error {
			return call(ctx, l.SetModel, k.SetModel, func(m *pb.SetModelResponse) { out.Kind = &pb.CommandResult_SetModel{SetModel: m} })
		})
	case *pb.Command_SetApprovalMode:
		err = on(k.SetApprovalMode.SessionId, func() error {
			return call(ctx, l.SetApprovalMode, k.SetApprovalMode, func(m *pb.SetApprovalModeResponse) {
				out.Kind = &pb.CommandResult_SetApprovalMode{SetApprovalMode: m}
			})
		})
	case *pb.Command_RenameSession:
		err = on(k.RenameSession.SessionId, func() error {
			return call(ctx, l.RenameSession, k.RenameSession, func(m *pb.RenameSessionResponse) {
				out.Kind = &pb.CommandResult_RenameSession{RenameSession: m}
			})
		})
	case *pb.Command_Compact:
		err = on(k.Compact.SessionId, func() error {
			return call(ctx, l.Compact, k.Compact, func(m *pb.CompactResponse) { out.Kind = &pb.CommandResult_Compact{Compact: m} })
		})
	case *pb.Command_AnswerPlan:
		err = on(k.AnswerPlan.SessionId, func() error {
			return call(ctx, l.AnswerPlan, k.AnswerPlan, func(m *pb.AnswerPlanResponse) { out.Kind = &pb.CommandResult_AnswerPlan{AnswerPlan: m} })
		})
	case *pb.Command_OpenTerminal:
		err = on(k.OpenTerminal.SessionId, func() error {
			if err := c.openTerminal(ctx, sessionID, k.OpenTerminal.StreamId); err != nil {
				return outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, err))
			}
			out.Kind = &pb.CommandResult_OpenTerminal{OpenTerminal: &pb.OpenTerminalResponse{}}
			return nil
		})
	case *pb.Command_ResumeSession:
		err = on(k.ResumeSession.SessionId, func() error {
			return call(ctx, l.ResumeSession, k.ResumeSession, func(m *pb.ResumeSessionResponse) {
				out.Kind = &pb.CommandResult_ResumeSession{ResumeSession: m}
			})
		})
	case *pb.Command_ForkSession:
		err = on(k.ForkSession.SessionId, func() error {
			return call(ctx, l.ForkSession, k.ForkSession, func(m *pb.ForkSessionResponse) {
				out.Kind = &pb.CommandResult_ForkSession{ForkSession: m}
			})
		})
	case *pb.Command_CreateSession:
		err = machine(func() error {
			req := k.CreateSession
			// A remote client's environment means nothing here: the
			// session starts through the machine's login shell, which
			// builds one from its own configuration.
			req.Env = nil
			return call(ctx, l.CreateSession, req, func(m *pb.CreateSessionResponse) { out.Kind = &pb.CommandResult_CreateSession{CreateSession: m} })
		})
	case *pb.Command_ListModels:
		err = machine(func() error {
			return call(ctx, l.ListModels, k.ListModels, func(m *pb.ListModelsResponse) { out.Kind = &pb.CommandResult_ListModels{ListModels: m} })
		})
	case *pb.Command_ListDirectories:
		err = machine(func() error {
			return call(ctx, l.ListDirectories, k.ListDirectories, func(m *pb.ListDirectoriesResponse) {
				out.Kind = &pb.CommandResult_ListDirectories{ListDirectories: m}
			})
		})
	case *pb.Command_GetSettings:
		err = machine(func() error {
			return call(ctx, l.GetSettings, k.GetSettings, func(m *pb.GetSettingsResponse) { out.Kind = &pb.CommandResult_GetSettings{GetSettings: m} })
		})
	case *pb.Command_ProbeLatency:
		err = machine(func() error {
			if !k.ProbeLatency.GetWork() {
				out.Kind = &pb.CommandResult_ProbeLatency{ProbeLatency: &pb.ProbeLatencyResponse{}}
				return nil
			}
			execStart := c.admissionNow()
			if err := r.backend.ProbeWork(ctx); err != nil {
				return err
			}
			execUs := max(int64(0), c.admissionNow().Sub(execStart).Microseconds())
			out.Kind = &pb.CommandResult_ProbeLatency{ProbeLatency: &pb.ProbeLatencyResponse{ExecuteUs: execUs}}
			return nil
		})
	case *pb.Command_BeginBlobWrite:
		err = machine(func() error {
			return call(ctx, l.BeginBlobWrite, k.BeginBlobWrite, func(m *pb.BeginBlobWriteResponse) {
				out.Kind = &pb.CommandResult_BeginBlobWrite{BeginBlobWrite: m}
			})
		})
	case *pb.Command_WriteBlobChunk:
		err = machine(func() error {
			return call(ctx, l.WriteBlobChunk, k.WriteBlobChunk, func(m *pb.WriteBlobChunkResponse) {
				out.Kind = &pb.CommandResult_WriteBlobChunk{WriteBlobChunk: m}
			})
		})
	case *pb.Command_GetBlobWriteStatus:
		err = machine(func() error {
			return call(ctx, l.GetBlobWriteStatus, k.GetBlobWriteStatus, func(m *pb.GetBlobWriteStatusResponse) {
				out.Kind = &pb.CommandResult_GetBlobWriteStatus{GetBlobWriteStatus: m}
			})
		})
	case *pb.Command_CommitBlobWrite:
		err = machine(func() error {
			return call(ctx, l.CommitBlobWrite, k.CommitBlobWrite, func(m *pb.CommitBlobWriteResponse) {
				out.Kind = &pb.CommandResult_CommitBlobWrite{CommitBlobWrite: m}
			})
		})
	case *pb.Command_AbortBlobWrite:
		err = machine(func() error {
			return call(ctx, l.AbortBlobWrite, k.AbortBlobWrite, func(m *pb.AbortBlobWriteResponse) {
				out.Kind = &pb.CommandResult_AbortBlobWrite{AbortBlobWrite: m}
			})
		})
	case *pb.Command_GetMachineStatus:
		err = machine(func() error {
			return call(ctx, l.GetMachineStatus, k.GetMachineStatus, func(m *pb.MachineStatus) { out.Kind = &pb.CommandResult_MachineStatus{MachineStatus: m} })
		})
	case *pb.Command_GetUsageStats:
		err = machine(func() error {
			return call(ctx, l.GetUsageStats, k.GetUsageStats, func(m *pb.UsageStatsResponse) { out.Kind = &pb.CommandResult_UsageStats{UsageStats: m} })
		})
	case *pb.Command_GetLiveSnapshot:
		err = on(k.GetLiveSnapshot.SessionId, func() error {
			owner, ok := r.backend.(interface {
				LiveSnapshot(context.Context, string) (*pb.LiveSnapshot, error)
			})
			if !ok {
				return connect.NewError(connect.CodeFailedPrecondition, errors.New("live owner snapshot unavailable"))
			}
			snapshot, err := owner.LiveSnapshot(ctx, sessionID)
			if err != nil {
				return err
			}
			if proto.Size(snapshot) > 512<<10 {
				return connect.NewError(connect.CodeResourceExhausted, errors.New("live snapshot too large; use native terminal"))
			}
			out.Kind = &pb.CommandResult_LiveSnapshot{LiveSnapshot: snapshot}
			return nil
		})

	case *pb.Command_ReadBlobChunk:
		sf := k.ReadBlobChunk.GetSource().GetSharedFile()
		if sf == nil {
			err = outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("unsupported blob read source")))
			break
		}
		err = on(sf.SessionId, func() error {
			return call(ctx, l.ReadBlobChunk, k.ReadBlobChunk, func(m *pb.ReadBlobChunkResponse) {
				out.Kind = &pb.CommandResult_ReadBlobChunk{ReadBlobChunk: m}
			})
		})
	case *pb.Command_Schedule:
		err = machine(func() error {
			return call(ctx, l.Schedule, k.Schedule, func(m *pb.ScheduleResponse) {
				out.Kind = &pb.CommandResult_Schedule{Schedule: m}
			})
		})
	case *pb.Command_UpdateSettings:
		err = machine(func() error {
			return call(ctx, l.UpdateSettings, k.UpdateSettings, func(m *pb.UpdateSettingsResponse) {
				out.Kind = &pb.CommandResult_UpdateSettings{UpdateSettings: m}
			})
		})
	default:
		out.ErrorCode = connect.CodeUnimplemented.String()
		out.ErrorMessage = "this daemon does not know the command; update remote-agent"
		return out, deviceauth.Rejected
	}
	if err != nil {
		out.Kind = nil
		out.ErrorCode = connect.CodeOf(err).String()
		// Some Backend methods return context errors directly rather than
		// passing through the local RPC error mapper.
		_, openingTerminal := cmd.Kind.(*pb.Command_OpenTerminal)
		var generationConflict *protocol.GenerationConflictError
		var revisionConflict *protocol.RevisionConflictError
		switch {
		case openingTerminal && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)):
			// openTerminal cleans up on every error before serving the stream.
			out.ErrorCode = connect.CodeFailedPrecondition.String()
		case errors.As(err, &revisionConflict):
			out.ErrorCode = "revision_conflict"
		case errors.As(err, &generationConflict):
			out.ErrorCode = "generation_conflict"
		case errors.Is(err, context.Canceled):
			out.ErrorCode = connect.CodeCanceled.String()
		case errors.Is(err, context.DeadlineExceeded):
			out.ErrorCode = connect.CodeDeadlineExceeded.String()
		}
		if code := protocol.MachineErrorCode(err); code != "" && connect.CodeOf(err) != connect.CodeAborted {
			out.ErrorCode = code
		}

		var ce *connect.Error
		if errors.As(err, &ce) {
			out.ErrorMessage = ce.Message()
		} else {
			out.ErrorMessage = err.Error()
		}
	}
	// Read-only failures cannot leave an unknown mutation. For mutations,
	// a response or a marker set at the actual backend decision is required.
	if err != nil && !deviceauth.IsReadOnlyCommand(cmd) && !outcome.IsFinalError(err) {
		return out, deviceauth.NoCategory
	}
	var revision *protocol.RevisionConflictError
	var generation *protocol.GenerationConflictError
	if errors.As(err, &revision) || errors.As(err, &generation) {
		return out, deviceauth.BusinessConflict
	}
	return out, deviceauth.Executed
}

// call runs one local API method and hands its response to set.
func call[Q, R any](ctx context.Context, fn func(context.Context, *connect.Request[Q]) (*connect.Response[R], error), req *Q, set func(*R)) error {
	res, err := fn(ctx, connect.NewRequest(req))
	if err != nil {
		return err
	}
	set(res.Msg)
	return nil
}
