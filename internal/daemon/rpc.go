package daemon

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/i18n"
	"github.com/Lewin671/remote-agent/internal/machinestatus"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

type handler struct {
	remoteagentv1connect.UnimplementedLocalServiceHandler
	d       *Daemon
	openDir func(string) (directoryReader, error)
}

func rpcErr(err error) (mapped error) {
	// Completion evidence is orthogonal to the local RPC diagnostic mapping.
	// Do not let a marker bypass not_found/context normalization.
	final := outcome.IsFinalError(err)
	defer func() {
		if final && mapped != nil && !outcome.IsFinalError(mapped) {
			mapped = outcome.FinalError(mapped)
		}
	}()

	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	case errors.Is(err, agent.ErrDeliveryUnconfirmed):
		return connect.NewError(connect.CodeAborted, err)
	case errors.Is(err, errNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, errRemoteAnswerTruncated), errors.Is(err, errExited), errors.Is(err, errExpired), errors.Is(err, errNotAnswering), errors.Is(err, errWriting), errors.Is(err, errRunning), errors.Is(err, errUnsettled),
		errors.Is(err, errForkBusy), errors.Is(err, errForkEmpty), errors.Is(err, errQueueUnreadable),
		errors.Is(err, errBusy), errors.Is(err, errNotReady), errors.Is(err, errNoPlan), errors.Is(err, errHeldChanged), errors.Is(err, agent.ErrUnsupported), errors.Is(err, agent.ErrBackground):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return err
	}
	return connect.NewError(connect.CodeUnknown, err)
}

func (h *handler) CreateSession(ctx context.Context, req *connect.Request[pb.CreateSessionRequest]) (*connect.Response[pb.CreateSessionResponse], error) {
	// No environment means the caller is not a terminal on this machine:
	// a client's command arrives through the relay, which drops what the
	// phone's environment would name. Such a session starts through the
	// user's login shell so that its environment is the machine's own,
	// computed at that moment.
	terminal := len(req.Msg.Env) > 0
	s, err := h.d.createByContext(ctx, req.Msg, originOf(ctx), !terminal, terminal, "the terminal's PATH")
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, h.d.rpcErr(err)
	}
	if machinestatus.NoSpace(err) {
		return nil, h.d.rpcErr(err)
	}
	if err != nil && queueAccepted(err) {
		// The error names the live session and its accepted first request.
		// Do not misclassify a recording failure as invalid creation input.
		return nil, h.d.rpcErr(err)
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return nil, err
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return connect.NewResponse(&pb.CreateSessionResponse{Session: s.info()}), nil
}

func (h *handler) ListSessions(ctx context.Context, req *connect.Request[pb.ListSessionsRequest]) (*connect.Response[pb.ListSessionsResponse], error) {
	return connect.NewResponse(&pb.ListSessionsResponse{Sessions: h.d.list(req.Msg.IncludeExited)}), nil
}

func (h *handler) GetSession(ctx context.Context, req *connect.Request[pb.GetSessionRequest]) (*connect.Response[pb.GetSessionResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.GetSessionResponse{Session: s.info()}), nil
}

func (h *handler) Send(ctx context.Context, req *connect.Request[pb.SendRequest]) (*connect.Response[pb.SendResponse], error) {
	if req.Msg.Text == "" && len(req.Msg.ImageIds) == 0 && len(req.Msg.FileIds) == 0 {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("text is empty")))
	}
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	origin := originOf(ctx)
	pos, err := s.enqueueInputContext(ctx, req.Msg.Text, req.Msg.RequestId, nil, nil, origin, req.Msg.Mode, nil, func(id string) (messageUploads, error) {
		if len(req.Msg.ImageIds) == 0 && len(req.Msg.FileIds) == 0 {
			return messageUploads{}, nil
		}
		owner, err := imageOwner(origin)
		if err != nil {
			return messageUploads{}, err
		}
		return s.d.uploadsMgr().TakeUploadsContext(ctx, req.Msg.ImageIds, req.Msg.FileIds, owner, s.meta.ID, id)
	})
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.SendResponse{QueuePosition: int32(pos)}), nil
}

func (h *handler) ResumeInput(ctx context.Context, req *connect.Request[pb.ResumeInputRequest]) (*connect.Response[pb.ResumeInputResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.resumeInputBy(req.Msg.RequestId, originOf(ctx)); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.ResumeInputResponse{}), nil
}

func (h *handler) Interrupt(ctx context.Context, req *connect.Request[pb.InterruptRequest]) (*connect.Response[pb.InterruptResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	ok, err := s.interruptBy(ctx, originOf(ctx))
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.InterruptResponse{Interrupted: ok}), nil
}

func (h *handler) StopSession(ctx context.Context, req *connect.Request[pb.StopSessionRequest]) (*connect.Response[pb.StopSessionResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.killContext(ctx); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.StopSessionResponse{}), nil
}

func (h *handler) ResolveApproval(ctx context.Context, req *connect.Request[pb.ResolveApprovalRequest]) (*connect.Response[pb.ResolveApprovalResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.resolveBy(ctx, req.Msg.ApprovalId, req.Msg.Allow, req.Msg.Always, req.Msg.Message, originOf(ctx)); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.ResolveApprovalResponse{}), nil
}

func (h *handler) AnswerQuestion(ctx context.Context, req *connect.Request[pb.AnswerQuestionRequest]) (*connect.Response[pb.AnswerQuestionResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	options := req.Msg.Options
	if len(options) == 0 {
		options = []int32{req.Msg.Option}
	}
	if err := s.answerBy(ctx, req.Msg.QuestionId, options, req.Msg.QuestionIndex, originOf(ctx)); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.AnswerQuestionResponse{}), nil
}

func (h *handler) WatchEvents(ctx context.Context, req *connect.Request[pb.WatchEventsRequest], stream *connect.ServerStream[pb.WatchEventsResponse]) error {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return rpcErr(err)
	}
	after := req.Msg.AfterSeq
	for {
		changed, err := s.log.EachSince(after, func(e *pb.Event) error {
			if err := stream.Send(&pb.WatchEventsResponse{Event: e}); err != nil {
				return err
			}
			after = e.Seq
			return nil
		})
		if err != nil {
			if errors.Is(err, eventlog.ErrClosed) {
				s.mu.Lock()
				pruned := s.pruned
				s.mu.Unlock()
				if pruned {
					return rpcErr(outcome.FinalError(errNotFound))
				}
			}
			return err
		}
		if !req.Msg.Follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
	}
}

func (h *handler) Hook(ctx context.Context, req *connect.Request[pb.HookRequest]) (*connect.Response[pb.HookResponse], error) {
	s, err := h.d.hookSession(ctx, req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	p, err := s.ag.DecodeHook(req.Msg.Payload)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	out, err := s.hook(ctx, p)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.HookResponse{Output: out}), nil
}

func (h *handler) CancelInput(ctx context.Context, req *connect.Request[pb.CancelInputRequest]) (*connect.Response[pb.CancelInputResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.cancelInputBy(req.Msg.RequestId, originOf(ctx)); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.CancelInputResponse{}), nil
}

func (h *handler) SetModel(ctx context.Context, req *connect.Request[pb.SetModelRequest]) (*connect.Response[pb.SetModelResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.setModelBy(ctx, req.Msg.Model, req.Msg.Effort, originOf(ctx)); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.SetModelResponse{}), nil
}

func (h *handler) ListModels(ctx context.Context, req *connect.Request[pb.ListModelsRequest]) (*connect.Response[pb.ListModelsResponse], error) {
	res, err := h.d.listModelsContext(ctx, req.Msg.Agent)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, h.d.rpcErr(err)
	}
	if errors.Is(err, agent.ErrUnsupported) {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	return connect.NewResponse(res), nil
}

func (h *handler) SetApprovalMode(ctx context.Context, req *connect.Request[pb.SetApprovalModeRequest]) (*connect.Response[pb.SetApprovalModeResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.setApprovalModeBy(ctx, req.Msg.Mode, originOf(ctx)); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.SetApprovalModeResponse{}), nil
}

func (h *handler) RenameSession(ctx context.Context, req *connect.Request[pb.RenameSessionRequest]) (*connect.Response[pb.RenameSessionResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.rename(req.Msg.Title); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.RenameSessionResponse{}), nil
}

func (h *handler) Compact(ctx context.Context, req *connect.Request[pb.CompactRequest]) (*connect.Response[pb.CompactResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.compactContext(ctx); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.CompactResponse{}), nil
}

func (h *handler) AnswerPlan(ctx context.Context, req *connect.Request[pb.AnswerPlanRequest]) (*connect.Response[pb.AnswerPlanResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if err := s.answerPlanBy(ctx, req.Msg.Choice, originOf(ctx)); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.AnswerPlanResponse{}), nil
}

func (h *handler) ListDirectories(ctx context.Context, req *connect.Request[pb.ListDirectoriesRequest]) (*connect.Response[pb.ListDirectoriesResponse], error) {
	res, err := listDirectories(ctx, req.Msg.Path, h.openDir)
	if connect.CodeOf(err) == connect.CodeResourceExhausted || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, h.d.rpcErr(err)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return connect.NewResponse(res), nil
}

func (h *handler) GetSettings(ctx context.Context, req *connect.Request[pb.GetSettingsRequest]) (*connect.Response[pb.GetSettingsResponse], error) {
	settings, err := h.d.settingsContext(ctx)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	usage, err := h.d.imageStorageSnapshot(ctx)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.GetSettingsResponse{Settings: settings, ImageStorage: usage}), nil
}

func (h *handler) UpdateSettings(ctx context.Context, req *connect.Request[pb.UpdateSettingsRequest]) (*connect.Response[pb.UpdateSettingsResponse], error) {
	if req.Msg.Settings == nil && req.Msg.ToggleAgent == nil {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("settings are required")))
	}
	if req.Msg.ToggleAgent != nil && req.Msg.ToggleEnabled == nil {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("toggle_enabled is required with toggle_agent")))
	}
	st, err := h.d.updateSettingsReq(req.Msg)
	if err != nil {
		if e := h.d.diskError(err); e != nil {
			return nil, e
		}
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			return nil, err
		}
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	usage, err := h.d.imageStorage(req.Msg.CleanImages)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.UpdateSettingsResponse{Settings: st, ImageStorage: usage}), nil
}

func (h *handler) ResumeSession(ctx context.Context, req *connect.Request[pb.ResumeSessionRequest]) (*connect.Response[pb.ResumeSessionResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	if _, err := h.d.resumeContextBy(ctx, s.meta.ID, originOf(ctx)); err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.ResumeSessionResponse{Session: s.info()}), nil
}

func (h *handler) ForkSession(ctx context.Context, req *connect.Request[pb.ForkSessionRequest]) (*connect.Response[pb.ForkSessionResponse], error) {
	s, err := h.d.session(req.Msg.SessionId)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	fork, err := h.d.forkContext(ctx, s.meta.ID, originOf(ctx))
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.ForkSessionResponse{Session: fork.info()}), nil
}

func (h *handler) BeginBlobWrite(ctx context.Context, req *connect.Request[pb.BeginBlobWriteRequest]) (*connect.Response[pb.BeginBlobWriteResponse], error) {
	owner, err := imageOwner(originOf(ctx))
	if err != nil {
		return nil, err
	}
	st, err := h.d.uploadsMgr().BeginContext(ctx, req.Msg, owner)
	if err != nil {
		return nil, h.d.uploadErr(err)
	}
	return connect.NewResponse(&pb.BeginBlobWriteResponse{Status: st}), nil
}

func (h *handler) WriteBlobChunk(ctx context.Context, req *connect.Request[pb.WriteBlobChunkRequest]) (*connect.Response[pb.WriteBlobChunkResponse], error) {
	owner, err := imageOwner(originOf(ctx))
	if err != nil {
		return nil, err
	}
	st, err := h.d.uploadsMgr().WriteChunkContext(ctx, req.Msg, owner)
	if err != nil {
		return nil, h.d.uploadErr(err)
	}
	return connect.NewResponse(&pb.WriteBlobChunkResponse{Status: st}), nil
}

func (h *handler) GetBlobWriteStatus(ctx context.Context, req *connect.Request[pb.GetBlobWriteStatusRequest]) (*connect.Response[pb.GetBlobWriteStatusResponse], error) {
	owner, err := imageOwner(originOf(ctx))
	if err != nil {
		return nil, err
	}
	st, err := h.d.uploadsMgr().Status(ctx, req.Msg.TransferId, owner)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, h.d.rpcErr(err)
		}
		return nil, h.d.uploadErr(err)
	}
	return connect.NewResponse(&pb.GetBlobWriteStatusResponse{Status: st}), nil
}

func (h *handler) CommitBlobWrite(ctx context.Context, req *connect.Request[pb.CommitBlobWriteRequest]) (*connect.Response[pb.CommitBlobWriteResponse], error) {
	owner, err := imageOwner(originOf(ctx))
	if err != nil {
		return nil, err
	}
	st, err := h.d.uploadsMgr().CommitContext(ctx, req.Msg.TransferId, owner)
	if err != nil {
		return nil, h.d.uploadErr(err)
	}
	return connect.NewResponse(&pb.CommitBlobWriteResponse{Status: st}), nil
}

func (h *handler) AbortBlobWrite(ctx context.Context, req *connect.Request[pb.AbortBlobWriteRequest]) (*connect.Response[pb.AbortBlobWriteResponse], error) {
	owner, err := imageOwner(originOf(ctx))
	if err != nil {
		return nil, err
	}
	if err := h.d.uploadsMgr().AbortContext(ctx, req.Msg.TransferId, owner); err != nil {
		return nil, h.d.uploadErr(err)
	}
	return connect.NewResponse(&pb.AbortBlobWriteResponse{}), nil
}

// uploadErr keeps the codes of upload errors and hides the others, which
// may name files.
func uploadErr(err error) (mapped error) {
	final := outcome.IsFinalError(err)
	defer func() {
		if final && mapped != nil {
			mapped = outcome.FinalError(mapped)
		}
	}()
	var ce *connect.Error
	if errors.As(err, &ce) {
		return err
	}
	slog.Error("blob upload", "err", errClass(err))
	return connect.NewError(connect.CodeInternal, errors.New("the machine could not store the attachment"))
}

// SendFile serves the session MCP's send_file. It is local only: a
// forwarded client command never reaches it, and a client origin is refused.
func (h *handler) SendFile(ctx context.Context, req *connect.Request[pb.SendFileRequest]) (*connect.Response[pb.SendFileResponse], error) {
	if o := originOf(ctx); o.GetKind() != pb.OriginKind_ORIGIN_KIND_LOCAL {
		return nil, outcome.FinalError(connect.NewError(connect.CodePermissionDenied, errors.New("send_file is only for the session's local MCP")))
	}
	f, err := h.d.sendFile(ctx, req.Msg.SessionId, req.Header().Get(schedule.MCPScopeHeader), req.Msg.Path)
	if err != nil {
		if e := h.d.diskError(err); e != nil {
			return nil, e
		}
		return nil, sharedErr(err)
	}
	return connect.NewResponse(&pb.SendFileResponse{File: f}), nil
}

// ReadBlobChunk is read-only. The relay forwards it only from the
// account's Client devices (a Command's sender must be a Client), and
// local callers share the machine's trust domain.
func (h *handler) ReadBlobChunk(ctx context.Context, req *connect.Request[pb.ReadBlobChunkRequest]) (*connect.Response[pb.ReadBlobChunkResponse], error) {
	switch o := originOf(ctx); {
	case o.GetKind() == pb.OriginKind_ORIGIN_KIND_LOCAL:
	case o.GetKind() == pb.OriginKind_ORIGIN_KIND_CLIENT && o.DeviceId != "":
	default:
		return nil, outcome.FinalError(connect.NewError(connect.CodePermissionDenied, errors.New(i18n.AttachmentSharedClientsOnly("zh-CN"))))
	}
	res, err := h.d.uploadsMgr().ReadBlobChunkContext(ctx, req.Msg)
	if err != nil {
		return nil, sharedErr(err)
	}
	return connect.NewResponse(res), nil
}

// sharedErr keeps the codes of shared-file errors and hides the others,
// which may name files.
func sharedErr(err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return rpcErr(err)
	}
	slog.Error("shared file", "err", errClass(err))
	mapped := connect.NewError(connect.CodeInternal, errors.New(i18n.AttachmentSharedFailed("zh-CN")))
	if outcome.IsFinalError(err) {
		return outcome.FinalError(mapped)
	}
	return mapped
}

func (h *handler) Schedule(ctx context.Context, req *connect.Request[pb.ScheduleRequest]) (*connect.Response[pb.ScheduleResponse], error) {
	origin := originOf(ctx)
	scope := req.Header().Get(schedule.MCPScopeHeader)
	b, err := h.d.schedulesMgr().Execute(ctx, req.Msg, origin, scope)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.ScheduleResponse{ResultJson: b}), nil
}
