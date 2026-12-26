package relay

import (
	"context"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/internal/transport/direct"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
)

func (p *directPeer) enqueueHigh(raw []byte, deadline time.Time) bool {
	if len(raw) == 0 || len(raw) > (1<<20) {
		return false
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if len(p.highQueue) >= directResultQueueMaxItems || p.highBytes+len(raw) > directResultQueueMaxBytes {
		return false
	}
	p.highQueue = append(p.highQueue, peerWriteItem{raw: raw, deadline: deadline})
	p.highBytes += len(raw)
	notify(p.writeWake)
	return true
}

func (p *directPeer) enqueueTerm(raw []byte, deadline time.Time) bool {
	if len(raw) == 0 || len(raw) > (1<<20) {
		return false
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if len(p.termQueue) >= directTermQueueMaxItems || p.termBytes+len(raw) > directTermQueueMaxBytes {
		return false
	}
	p.termQueue = append(p.termQueue, peerWriteItem{raw: raw, deadline: deadline})
	p.termBytes += len(raw)
	notify(p.writeWake)
	return true
}

func (p *directPeer) enqueueLow(raw []byte) bool {
	if len(raw) == 0 || len(raw) > direct.MaxSingleFragmentBytes {
		return false
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if len(p.lowQueue) >= directEventQueueMaxItems || p.lowBytes+len(raw) > directEventQueueMaxBytes {
		return false
	}
	p.lowQueue = append(p.lowQueue, peerWriteItem{raw: raw})
	p.lowBytes += len(raw)
	notify(p.writeWake)
	return true
}

func (p *directPeer) clearWrites() {
	p.writeMu.Lock()
	p.highQueue = nil
	p.highBytes = 0
	p.termQueue = nil
	p.termBytes = 0
	p.lowQueue = nil
	p.lowBytes = 0
	p.activeWritePath = nil
	p.writeMu.Unlock()
}

func popQueueHead(q *[]peerWriteItem) peerWriteItem {
	s := *q
	item := s[0]
	n := len(s) - 1
	if n == 0 {
		s[0] = peerWriteItem{}
		*q = nil
		return item
	}
	copy(s[:n], s[1:])
	s[n] = peerWriteItem{}
	*q = s[:n]
	return item
}

func (p *directPeer) popWrite() (item peerWriteItem, isHigh, ok bool) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.popWriteLocked()
}

func (p *directPeer) popWriteFor(path *direct.Path) (item peerWriteItem, isHigh, ok, active bool) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	select {
	case <-path.Done():
		return peerWriteItem{}, false, false, false
	default:
	}
	if p.activeWritePath != nil && p.activeWritePath != path {
		return peerWriteItem{}, false, false, false
	}
	item, isHigh, ok = p.popWriteLocked()
	return item, isHigh, ok, true
}

func (p *directPeer) popWriteLocked() (item peerWriteItem, isHigh, ok bool) {
	if len(p.highQueue) > 0 {
		item = popQueueHead(&p.highQueue)
		p.highBytes -= len(item.raw)
		return item, true, true
	}
	if len(p.termQueue) > 0 {
		item = popQueueHead(&p.termQueue)
		p.termBytes -= len(item.raw)
		return item, true, true
	}
	if len(p.lowQueue) > 0 {
		item = popQueueHead(&p.lowQueue)
		p.lowBytes -= len(item.raw)
		return item, false, true
	}
	return peerWriteItem{}, false, false
}

func (m *directManager) activePeerFor(peerID string) (*directPeer, bool) {
	if m == nil || peerID == "" {
		return nil, false
	}
	m.mu.Lock()
	p := m.active[peerID]
	hasRead := p != nil && p.paths[0] != nil
	m.mu.Unlock()
	if !hasRead || !m.peerAuthorized(p) {
		return nil, false
	}
	return p, true
}

func (m *directManager) writePath(peer *directPeer, path *direct.Path) {
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-path.Done():
			return
		default:
		}
		item, isHigh, ok, active := peer.popWriteFor(path)
		if !active {
			return
		}
		if !ok {
			select {
			case <-m.ctx.Done():
				return
			case <-path.Done():
				return
			case <-peer.writeWake:
				continue
			}
		}
		if !m.peerAuthorized(peer) {
			continue
		}
		if isHigh {
			now := m.d.security.now()
			dl := item.deadline.UnixMilli()
			if dl <= 0 || uint64(dl) <= now {
				continue
			}
			remMs := uint64(dl) - now
			ctx, cancel := context.WithTimeout(m.ctx, time.Duration(remMs)*time.Millisecond)
			_ = path.Write(ctx, item.raw)
			cancel()
			continue
		}
		path.TryWriteLow(item.raw, directLowMaxBuffered)
	}
}

func (m *directManager) readPath(peer *directPeer, use uint64, path *direct.Path) {
	defer func() {
		path.Close()
		path.Wait()
		if use == 1 {
			m.mu.Lock()
			wasActive := peer.paths[0] == path
			if wasActive {
				peer.paths[0] = nil
				peer.writeMu.Lock()
				if peer.activeWritePath == path {
					peer.activeWritePath = nil
				}
				peer.writeMu.Unlock()
				m.reconcileTailersLocked(nil)
				notify(m.maintWake)
			}
			cur := m.active[peer.binding.Peer.ID]
			notifyClosed := wasActive && (cur == nil || cur == peer)
			m.mu.Unlock()
			// N-L: only notify terminal hub if the closed path was still the active use=1 path
			// and this session has not been superseded by a newer active session for the peer.
			if notifyClosed && m.d != nil && m.d.endpoint != nil {
				m.d.endpoint.onDirectPeerPathClosed(peer.binding.Peer.ID)
			}
		}
	}()
	// This local gate has no endpoint lock: AcceptOptions invokes it while the
	// endpoint atomically checks the full peer binding under its admission lock.
	allow := func() bool { return m.peerAllowed(peer) }
	for {
		raw, err := path.Read(m.ctx)
		if err != nil {
			return
		}
		env := &pb.Envelope{}
		if proto.Unmarshal(raw, env) != nil {
			continue
		}
		wire, err := deviceauth.FromEnvelope(env)
		if err != nil {
			continue
		}
		header, err := devicesec.ParseHeader(wire.Header)
		if err != nil || header.Sender != peer.binding.Peer.ID || header.Machine != m.d.acct.DeviceID {
			continue
		}
		if use == 1 && header.Purpose.Control() && header.Purpose != devicesec.Command {
			if m.peerAuthorized(peer) && m.d != nil && m.d.endpoint != nil {
				m.d.endpoint.handleDirectTerminalInput(peer.binding.Peer.ID, header.Request, raw)
			}
			continue
		}
		if header.Purpose != devicesec.Command {
			continue
		}
		deadline := time.UnixMilli(int64(header.Deadline))
		m.d.endpoint.dispatchDirect(m.ctx, peer.binding, use, allow, env, func(reply *pb.ForwardReply) {
			if reply.Result == nil || !m.peerAuthorized(peer) {
				return
			}
			raw, err := proto.Marshal(reply.Result)
			if err != nil {
				return
			}
			if use == 1 {
				peer.enqueueHigh(raw, deadline)
				return
			}
			path.TryWrite(raw, deadline)
		})
	}
}
func (m *directManager) send(peer string, out direct.Outbound) bool {
	return m.sendFor(peer, nil, out)
}

func (m *directManager) sendFor(peer string, owner *directPeer, out direct.Outbound) bool {
	f, err := peerwire.Parse(out.Raw, 5)
	if err != nil || len(f) != 5 {
		return false
	}
	class := int(f[3].U) - 1
	if class < 0 || class > 1 {
		return false
	}
	data, err := proto.Marshal(&pb.PeerFrame{Kind: &pb.PeerFrame_DirectedPeerFrame{DirectedPeerFrame: &pb.DirectedPeerFrame{ToDevice: f[2].B, FrameClass: pb.FrameClass(f[3].U), FrameId: f[4].B, Sealed: f[5].B}}})
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.path == nil {
		return false
	}
	usage := m.queued[peer]
	if usage == nil {
		usage = &directedUsage{}
	}
	frames, maxBytes := 256, 4<<20
	if class == 1 {
		frames, maxBytes = 512, 1<<20
	}
	if usage.frames[class] >= frames || usage.bytes[class]+len(data) > maxBytes || m.queuedBytes[0]+m.queuedBytes[1]+len(data) > 32<<20 || class == 0 && m.queuedBytes[0]+len(data) > 24<<20 {
		return false
	}
	queue := 1
	if class == 1 {
		queue = 0
	} else if !out.Critical {
		queue = 2
	}
	now := m.nowTime()
	until := minTime(now.Add(time.Second), time.UnixMilli(int64(out.Deadline)))
	if !now.Before(until) {
		return false
	}
	q := &peerOutput{peer, class, data, out, until}
	if !m.outgoing[queue].Push(peer, peer, len(data), q) {
		return false
	}
	if class == 0 && owner != nil && owner.initiated && owner.session != nil && !owner.session.Established() && len(f[4].B) == 16 {
		if m.probeOwners == nil {
			m.probeOwners = map[string]*directPeer{}
		}
		m.probeOwners[string(f[4].B)] = owner
	}
	usage.frames[class]++
	usage.bytes[class] += len(data)
	m.queued[peer] = usage
	m.queuedBytes[class] += len(data)
	notify(m.writeWake)
	notify(m.maintWake)
	return true
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
func (m *directManager) reserveRate(class, n int, now time.Time) bool {
	fps, bps, burst := 256.0, float64(4<<20), 256.0
	if class == 1 {
		fps, bps, burst = 512, 512<<10, 1024
	}
	b, ok := m.tokens[class].Take(transport.MonotonicMs(now), n, fps, bps, burst)
	m.tokens[class] = b
	return ok
}
func (m *directManager) releaseOutput(q *peerOutput) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseOutputLocked(q)
}
func (m *directManager) releaseOutputLocked(q *peerOutput) {
	u := m.queued[q.peer]
	u.frames[q.class]--
	u.bytes[q.class] -= len(q.data)
	m.queuedBytes[q.class] -= len(q.data)
	if u.frames == [2]int{} {
		delete(m.queued, q.peer)
	}
}
func (m *directManager) writeLoop() {
	for {
		m.mu.Lock()
		var q *peerOutput
		found := false
		anyPending := false
		expired := false
		path := m.path
		now := m.nowTime()
		var blockedClass [2]bool
		for i := range m.outgoing {
			if m.outgoing[i].Len() == 0 {
				continue
			}
			anyPending = true
			class := 0
			if i == 0 {
				class = 1
			}
			if blockedClass[class] {
				continue
			}
			cand, ok := m.outgoing[i].Pop(func(*peerOutput) bool { return true })
			if !ok {
				continue
			}
			if !now.Before(cand.until) {
				q = cand
				found = true
				expired = true
				break
			}
			if m.reserveRate(cand.class, len(cand.data), now) {
				q = cand
				found = true
				break
			}
			blockedClass[class] = true
			m.outgoing[i].Push(cand.peer, cand.peer, len(cand.data), cand)
		}
		m.mu.Unlock()
		if m.ctx.Err() != nil {
			return
		}
		if !anyPending {
			select {
			case <-m.ctx.Done():
				return
			case <-m.writeWake:
				continue
			}
		}
		if !found {
			timer := time.NewTimer(2 * time.Millisecond)
			select {
			case <-m.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		if !expired && path != nil && m.nowTime().Before(q.until) && q.out.Valid != nil && q.out.Valid() {
			// Optional signaling uses the shared main WebSocket's normal write
			// timeout; residence expiry only decides whether to drop before write.
			ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
			_ = path.Write(ctx, q.data)
			cancel()
		}
		m.releaseOutput(q)
	}
}
