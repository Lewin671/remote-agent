package server

import (
	"connectrpc.com/connect"
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// Hello frames contain only a token and routing identifiers, never an
// envelope. Bound pre-authentication buffers and connections independently
// of the larger authenticated frame limits.
const (
	maxStreamHelloBytes    = 4096
	maxPendingStreamHellos = 16
	maxDeviceStreams       = 16
	maxTotalStreams        = 512
)

// acquireStreamHello limits connections waiting for authentication across
// both WebSocket endpoints. Release after authentication or on any error.
func (s *Server) acquireStreamHello(w http.ResponseWriter) (func(), bool) {
	select {
	case s.pendingStreamHellos <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-s.pendingStreamHellos }) }, true
	default:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many pending stream authentications", http.StatusServiceUnavailable)
		return nil, false
	}
}

// streamAuth tracks both main and terminal connections for revocation.
type streamAuth struct {
	account string
	cancel  context.CancelFunc
}

type streamDeviceAccount struct {
	id      string
	account string
}

// Registration and revocation share a lock so a hello racing device deletion
// cannot leave an authenticated stream alive after revocation has finished.
// streamDevices lists the devices with open streams.
func (s *Server) streamDevices() []string {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	out := make([]string, 0, len(s.streams))
	for id := range s.streams {
		out = append(out, id)
	}
	return out
}

func (s *Server) streamDeviceAccounts() []streamDeviceAccount {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	out := make([]streamDeviceAccount, 0, len(s.streams))
	for id, set := range s.streams {
		acct := ""
		for a := range set {
			if a.account != "" {
				acct = a.account
				break
			}
		}
		out = append(out, streamDeviceAccount{id: id, account: acct})
	}
	return out
}

func (s *Server) beginStream(parent context.Context, token string) (context.Context, *device, context.CancelFunc, error) {
	for {
		if s.ctx.Err() != nil {
			return nil, nil, nil, context.Canceled
		}
		// Snapshot revokeEpoch before performing SQLite/securityHead I/O so
		// streamMu is never held across DB queries while preserving the exact
		// revocation invariant: any concurrent revokeStreams forces a re-check.
		epoch := s.revokeEpoch.Load()
		d, err := s.authenticate(parent, token)
		if err != nil {
			return nil, nil, nil, err
		}
		if err := s.authorizeDevice(parent, d, ""); err != nil {
			return nil, nil, nil, err
		}
		if s.testAfterStreamAuth != nil {
			s.testAfterStreamAuth()
		}
		s.streamMu.Lock()
		if s.ctx.Err() != nil {
			s.streamMu.Unlock()
			return nil, nil, nil, context.Canceled
		}
		if s.revokeEpoch.Load() != epoch {
			s.streamMu.Unlock()
			continue
		}
		if len(s.streams[d.id]) >= maxDeviceStreams {
			s.streamMu.Unlock()
			return nil, nil, nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many device streams"))
		}
		if s.totalStreams >= maxTotalStreams || s.accountStreams[d.account] >= planOf(d.plan).streams {
			s.streamMu.Unlock()
			return nil, nil, nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many streams"))
		}
		ctx, cancel := context.WithDeadline(parent, time.UnixMilli(d.expiresMs))
		a := &streamAuth{account: d.account, cancel: cancel}
		if s.streams[d.id] == nil {
			s.streams[d.id] = map[*streamAuth]struct{}{}
		}
		s.streams[d.id][a] = struct{}{}
		s.totalStreams++
		s.accountStreams[d.account]++
		s.streamMu.Unlock()
		release := func() {
			cancel()
			s.streamMu.Lock()
			defer s.streamMu.Unlock()
			if _, ok := s.streams[d.id][a]; ok {
				delete(s.streams[d.id], a)
				s.totalStreams--
				if s.accountStreams[d.account]--; s.accountStreams[d.account] <= 0 {
					delete(s.accountStreams, d.account)
				}
			}
			if len(s.streams[d.id]) == 0 {
				delete(s.streams, d.id)
			}
		}
		return ctx, d, release, nil
	}
}

func (s *Server) onDeviceTokensRevoked(deviceID string) {
	if deviceID == "" {
		return
	}
	s.revokeStreams(deviceID)
}

func (s *Server) revokeStreams(deviceID string) {
	if s.store != nil {
		s.store.bumpAuthEpoch()
	}
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	s.revokeEpoch.Add(1)
	for a := range s.streams[deviceID] {
		a.cancel()
	}
	// The entries go when each stream releases itself; counting them down
	// there keeps the counts per account right.
}
