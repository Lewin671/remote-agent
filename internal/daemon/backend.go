package daemon

import (
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/outcome"
)

// The methods below let the relay reach sessions; see relay.Backend.

// SessionIDs lists all sessions, including exited ones.
func (d *Daemon) SessionIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	ids := make([]string, 0, len(d.sessions))
	for id := range d.sessions {
		ids = append(ids, id)
	}
	return ids
}

// SessionInfo describes the session with the given full ID.
func (d *Daemon) SessionInfo(id string) (*pb.Session, error) {
	s, err := d.exact(id)
	if err != nil {
		return nil, err
	}
	return s.info(), nil
}

// EachEvents streams the session's events after seq from one stable
// snapshot and returns the channel closed when a later append occurs.
func (d *Daemon) EachEvents(id string, after uint64, fn func(*pb.Event) error) (<-chan struct{}, error) {
	s, err := d.exact(id)
	if err != nil {
		return nil, err
	}
	return s.log.EachSince(after, fn)
}

// EachEventsBackward visits the session's events before seq in reverse
// sequence order from one stable snapshot.
func (d *Daemon) EachEventsBackward(id string, before uint64, fn func(*pb.Event) error) error {
	s, err := d.exact(id)
	if err != nil {
		return err
	}
	return s.log.EachBackward(before, fn)
}

// SessionDir is the session's state directory.
func (d *Daemon) SessionDir(id string) string {
	s, err := d.exact(id)
	if err != nil {
		return ""
	}
	return s.dir
}

// Local returns the handler of the local API.
func (d *Daemon) Local() remoteagentv1connect.LocalServiceHandler { return &handler{d: d} }

func (d *Daemon) exact(id string) (*session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.sessions[id]
	if !ok {
		return nil, outcome.FinalError(errNotFound)
	}
	return s, nil
}

// Image returns what the relay must do about an image's display copy.
func (d *Daemon) Image(sessionID, imageID string) ImageToUpload {
	s, err := d.exact(sessionID)
	if err != nil {
		return ImageToUpload{Failed: true}
	}
	return s.images.Upload(imageID)
}

// ImageUploaded records whether the relay stored an image's display copy.
func (d *Daemon) ImageUploaded(sessionID, imageID string, ok bool, expiresMs int64) {
	if s, err := d.exact(sessionID); err == nil {
		s.images.Uploaded(imageID, ok, expiresMs)
	}
}

// SessionPublicationFailed translates an unpublishable scheduled conversation
// into a durable execution failure. Serializes publication refusal against
// scheduled input enqueue on s.lifecycleMu before invoking schedules outside
// all session locks.
func (d *Daemon) SessionPublicationFailed(id, reason string) error {
	if reason != "relay_session_limit" {
		return nil
	}
	s, err := d.exact(id)
	if err != nil {
		return err
	}
	s.lifecycleMu.Lock()
	s.mu.Lock()
	taskID, runID := s.meta.ScheduledTaskID, s.meta.ScheduledRunID
	if runID != "" {
		s.rejectedRunID = runID
	}
	s.mu.Unlock()
	s.lifecycleMu.Unlock()
	return d.schedulesMgr().FailSessionPublication(id, taskID, runID, reason)
}
