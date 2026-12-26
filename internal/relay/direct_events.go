package relay

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/eventview"
	"github.com/Lewin671/remote-agent/internal/transport/direct"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func (m *directManager) reconcileTailersLocked(initialAfter map[string]uint64) {
	if m.closed {
		return
	}
	wanted := map[string]struct{}{}
	for _, p := range m.active {
		if p == nil || p.session == nil || !p.session.Active() || !p.processValid.Load() || p.paths[0] == nil {
			continue
		}
		for sid := range p.subscribed {
			wanted[sid] = struct{}{}
		}
	}
	for sid, tr := range m.tailers {
		if _, ok := wanted[sid]; !ok {
			tr.cancel()
			delete(m.tailers, sid)
			m.invalidateSessionKeyCache(sid)
		}
	}
	for sid := range wanted {
		if _, ok := m.tailers[sid]; !ok {
			subCtx, subCancel := context.WithCancel(m.ctx)
			m.tailers[sid] = &directTailer{cancel: subCancel}
			startAfter, hasInitial := initialAfter[sid]
			start := m.startTail
			if start == nil {
				start = m.tailSession
			}
			m.workers.Go(func() { start(subCtx, sid, startAfter, hasInitial) })
		}
	}
}

func (m *directManager) invalidateSessionKeyCache(id string) {
	m.keyCacheMu.Lock()
	delete(m.keyCache, id)
	m.keyCacheMu.Unlock()
}

func (m *directManager) readSessionKey(id string) ([]byte, bool) {
	if m.d.endpoint == nil || m.d.endpoint.r == nil || m.d.endpoint.r.backend == nil {
		return nil, false
	}
	dir := m.d.endpoint.r.backend.SessionDir(id)
	if dir == "" {
		return nil, false
	}
	path := filepath.Join(dir, "relay.key")
	st, err := os.Stat(path)
	if err != nil || st.Size() != e2e.KeySize {
		m.invalidateSessionKeyCache(id)
		return nil, false
	}
	m.keyCacheMu.Lock()
	if cached, ok := m.keyCache[id]; ok &&
		cached.path == path &&
		cached.size == st.Size() &&
		cached.modTime.Equal(st.ModTime()) &&
		os.SameFile(cached.info, st) &&
		len(cached.key) == e2e.KeySize {
		key := cached.key
		m.keyCacheMu.Unlock()
		return key, true
	}
	m.keyCacheMu.Unlock()

	m.d.endpoint.r.keyMu.Lock()
	f, err := os.Open(path)
	if err != nil {
		m.d.endpoint.r.keyMu.Unlock()
		m.invalidateSessionKeyCache(id)
		return nil, false
	}
	fst, statErr := f.Stat()
	b, readErr := io.ReadAll(io.LimitReader(f, e2e.KeySize+1))
	_ = f.Close()
	m.d.endpoint.r.keyMu.Unlock()
	m.keyReads.Add(1)
	if statErr != nil || readErr != nil || len(b) != e2e.KeySize {
		m.invalidateSessionKeyCache(id)
		return nil, false
	}
	m.keyCacheMu.Lock()
	if m.keyCache == nil {
		m.keyCache = make(map[string]cachedSessionKey)
	} else if len(m.keyCache) >= directKeyCacheLimit {
		clear(m.keyCache)
	}
	m.keyCache[id] = cachedSessionKey{
		path:    path,
		info:    fst,
		modTime: fst.ModTime(),
		size:    fst.Size(),
		key:     b,
	}
	m.keyCacheMu.Unlock()
	return b, true
}

func (m *directManager) tailSession(ctx context.Context, sid string, after uint64, hasInitial bool) {
	if m.d.endpoint == nil || m.d.endpoint.r == nil || m.d.endpoint.r.backend == nil {
		return
	}
	backend := m.d.endpoint.r.backend
	if !hasInitial {
		for {
			info, err := backend.SessionInfo(sid)
			if err == nil {
				if info != nil {
					after = info.LastSeq
				}
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	for {
		if ctx.Err() != nil {
			return
		}
		key, hasKey := m.readSessionKey(sid)
		if !hasKey {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		var batch []*pb.Event
		nextAfter := after
		changed, err := backend.EachEvents(sid, after, func(e *pb.Event) error {
			if e.Seq > nextAfter {
				nextAfter = e.Seq
			}
			if len(batch) <= directEventMaxBatch {
				batch = append(batch, e)
			}
			return nil
		})
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		after = nextAfter
		if len(batch) > 0 && len(batch) <= directEventMaxBatch {
			for _, e := range batch {
				m.pushDirectEvent(ctx, key, sid, e, backend)
			}
		}
		if r := m.d.endpoint.r; r != nil && r.onDirectTail != nil {
			r.onDirectTail(sid, after)
		}
		if changed == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		} else {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
		}
	}
}

func (m *directManager) pushDirectEvent(ctx context.Context, key []byte, sid string, e *pb.Event, backend Backend) {
	if ctx.Err() != nil || e == nil {
		return
	}
	refs := agent.EventImages(e)
	var states map[string]ImageUpload
	for _, ref := range refs {
		if ref.Sync != pb.ImageSync_IMAGE_SYNC_SYNCED {
			continue
		}
		if states == nil {
			states = make(map[string]ImageUpload, len(refs))
		}
		st, ok := states[ref.ImageId]
		if !ok {
			st = backend.Image(sid, ref.ImageId)
			states[ref.ImageId] = st
		}
		if !st.Done && !st.Failed {
			return
		}
	}
	fitted := eventview.Fit(withImageStatesWith(e, func(imageID string) ImageUpload {
		if st, ok := states[imageID]; ok {
			return st
		}
		return backend.Image(sid, imageID)
	}))
	env, err := m.d.security.sealMessage(&pb.Header{
		Kind:      pb.PayloadKind_PAYLOAD_KIND_EVENT,
		MachineId: m.d.acct.DeviceID,
		SessionId: sid,
		Seq:       fitted.Seq,
		Sender:    m.d.acct.DeviceID,
	}, devicesec.Event, key, fitted)
	if err != nil {
		return
	}
	raw, err := proto.Marshal(env)
	if err != nil || len(raw) > direct.MaxSingleFragmentBytes {
		return
	}
	m.mu.Lock()
	var targets []*directPeer
	for _, p := range m.active {
		if p == nil || p.paths[0] == nil {
			continue
		}
		if _, ok := p.subscribed[sid]; ok {
			targets = append(targets, p)
		}
	}
	m.mu.Unlock()
	for _, p := range targets {
		if m.peerAuthorized(p) {
			p.enqueueLow(raw)
		}
	}
}
