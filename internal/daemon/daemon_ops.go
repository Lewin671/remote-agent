package daemon

import (
	"context"
	"errors"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

type invalidHookPayloadError struct{ err error }

func (e *invalidHookPayloadError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *invalidHookPayloadError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func (d *Daemon) sendInput(ctx context.Context, req *pb.SendRequest, origin *pb.Origin) (int, error) {
	s, err := d.session(req.SessionId)
	if err != nil {
		return 0, err
	}
	return s.enqueueInputContext(ctx, req.Text, req.RequestId, nil, nil, origin, req.Mode, nil, func(id string) (messageUploads, error) {
		if len(req.ImageIds) == 0 && len(req.FileIds) == 0 {
			return messageUploads{}, nil
		}
		owner, err := imageOwner(origin)
		if err != nil {
			return messageUploads{}, err
		}
		return s.d.uploads.TakeUploadsContext(ctx, req.ImageIds, req.FileIds, owner, s.meta.ID, id)
	})
}

func (d *Daemon) answerQuestion(ctx context.Context, req *pb.AnswerQuestionRequest, origin *pb.Origin) error {
	s, err := d.session(req.SessionId)
	if err != nil {
		return err
	}
	options := req.Options
	if len(options) == 0 {
		options = []int32{req.Option}
	}
	return s.answerBy(ctx, req.QuestionId, options, req.QuestionIndex, origin)
}

func (d *Daemon) handleHook(ctx context.Context, sessionID string, payload []byte) ([]byte, error) {
	s, err := d.hookSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	p, err := s.ag.DecodeHook(payload)
	if err != nil {
		return nil, &invalidHookPayloadError{err: err}
	}
	return s.hook(ctx, p)
}

func (d *Daemon) getSettings(ctx context.Context) (*pb.DaemonSettings, *pb.ImageStorageUsage, error) {
	st, err := d.settingsStore.GetContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	usage, err := d.uploads.UsageSnapshot(ctx)
	if err != nil {
		return nil, nil, err
	}
	return st, usage, nil
}

func (d *Daemon) updateSettings(ctx context.Context, req *pb.UpdateSettingsRequest) (*pb.DaemonSettings, *pb.ImageStorageUsage, error) {
	st, err := d.settingsStore.UpdateContext(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	usage, err := d.uploads.Storage(req.CleanImages)
	if err != nil {
		return nil, nil, err
	}
	return st, usage, nil
}

func (d *Daemon) executeSchedule(ctx context.Context, req *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	return d.schedules.Execute(ctx, req, origin, scope)
}

func (s *session) watchEvents(ctx context.Context, after uint64, follow bool, emit func(*pb.Event) error) error {
	for {
		changed, err := s.log.EachSince(after, func(e *pb.Event) error {
			if err := emit(e); err != nil {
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
					return outcome.FinalError(errNotFound)
				}
			}
			return err
		}
		if !follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
	}
}
