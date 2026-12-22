// Package direct adapts authenticated, negotiated WebRTC data channels to an
// opaque transport path. It has no authority to decrypt or execute commands.
package direct

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"github.com/pion/webrtc/v4"
	"google.golang.org/protobuf/proto"
)

const maxFrame = 16 << 10
const fragmentPayload = maxFrame - 128

const disconnectGrace = 3 * time.Second

// byeWait bounds awaitBye. Both channels of a closing association end within
// a scheduler turn of each other; the rest is margin.
const byeWait = 100 * time.Millisecond

// iceCheckBudget is how many checks Pion sends a candidate pair before giving
// it up for good; its default of 7 (about 1.4 s at the 200 ms check interval)
// is shorter than the peer can take to send its first check on that pair. As
// the controlling side Pion never re-checks a failed pair when the peer's
// check later arrives on it, so a peer behind a stateful firewall, whose
// checks then succeed, waits for a nomination that never comes. 50 checks
// keep each pair alive for the whole 10 s round.
const iceCheckBudget = 50

// settleWait is how long after its checks start Pion waits before it
// nominates a pair, whatever the candidate types. Pion nominates the best pair
// that has answered so far and never goes back on it, and with its defaults a
// host pair is taken on its first reply while a peer-reflexive one must wait a
// second: an IPv4 pair that answered once was picked before the IPv6 pair the
// peer itself was already using had a chance.
var settleWait = 500 * time.Millisecond

// ipv4Demotion is taken off the type preference (the top byte of the
// priority) of a remote IPv4 candidate, which puts every IPv4 pair below any
// IPv6 one, peer-reflexive included, and keeps the order among IPv4 ones.
// libwebrtc peers send on the IPv6 pair as soon as it works and move to the
// nominated pair only once their own check on it succeeds; until then the two
// sides use different pairs, and a phone that drops inbound packets on a flow
// it is not sending on loses everything the computer says (seen with a phone
// whose IPv6 source address differs from its host candidate, so that IPv6
// only ever pairs as peer-reflexive and ranked below the IPv4 host pair).
// An IPv4 pair Pion first learns from the peer's own check, before the
// candidate arrives, keeps the peer-reflexive priority that check carried;
// there the order rests on the peer ranking its IPv6 addresses above its IPv4
// ones, as libwebrtc does.
const ipv4Demotion = 40

// preferIPv6 returns the candidate line Pion is given for a remote candidate:
// unchanged unless its address is IPv4.
func preferIPv6(candidate string) string {
	fields := strings.Split(candidate, " ")
	if len(fields) < 8 || fields[6] != "typ" {
		return candidate
	}
	addr, err := netip.ParseAddr(fields[4])
	if err != nil || !addr.Unmap().Is4() {
		return candidate
	}
	priority, err := strconv.ParseUint(fields[3], 10, 32)
	if err != nil || priority>>24 < ipv4Demotion {
		return candidate
	}
	fields[3] = strconv.FormatUint(priority-ipv4Demotion<<24, 10)
	return strings.Join(fields, " ")
}

// MaxSingleFragmentBytes is the maximum payload size that fits in a single direct Fragment.
const MaxSingleFragmentBytes = fragmentPayload

var ErrClosed = errors.New("direct_closed")
var ErrLimit = errors.New("direct_limit")

type Config struct {
	Owner string
	Use   uint64

	Peer       string
	Generation uint64
	Pool       *Pool
	STUN       []string
	// Allow is checked before SDK work, every application frame, and every send.
	// It must read the process owner's current membership, lease and policy gate.
	Allow        func() bool
	LoopbackOnly bool // isolated integration tests only; never enabled by discovery
	// Port, when set, gives the host candidates one fixed UDP port.
	Port      *PortMux
	Candidate func(*webrtc.ICECandidateInit)
	State     func(webrtc.PeerConnectionState)
	// Why names the gate that currently refuses the path (diagnostics only).
	Why func() string
	// Ended is called once, after the path's own end line (diagnostics only).
	Ended func()
}
type partial struct {
	count, length uint32
	hash          []byte
	parts         map[uint32][]byte
	held, frames  int
	deadline      time.Time
}
type dataSender interface {
	ReadyState() webrtc.DataChannelState
	BufferedAmount() uint64
	Send([]byte) error
}

type message struct{ data []byte }
type Path struct {
	cfg             Config
	pc              *webrtc.PeerConnection
	data            dataSender
	probe           *webrtc.DataChannel
	ctx             context.Context
	cancel          context.CancelFunc
	once            sync.Once
	mu              sync.Mutex
	confirmed       bool
	confirmOnce     sync.Once
	confirmation    chan struct{}
	disconnectTimer *time.Timer
	disconnectSeq   uint64
	pending         map[string]*partial
	received        chan message
	ready, low      chan struct{}
	closed          chan struct{}
	sendMu          chan struct{}
	writers         sync.WaitGroup
	activeWriters   int
	diag            pathDiag
}

func New(ctx context.Context, cfg Config) (*Path, error) {
	if len(cfg.STUN) > 2 {
		return nil, ErrLimit
	}
	for _, address := range cfg.STUN {
		if !strings.HasPrefix(address, "stun:") || strings.Contains(address, "?") && !strings.HasSuffix(address, "?transport=udp") {
			return nil, ErrLimit
		}
	}
	if cfg.Pool == nil || cfg.Allow == nil || !cfg.Allow() || cfg.Generation == 0 || cfg.Use < 1 || cfg.Use > 2 || !cfg.Pool.acquire(cfg.Peer, cfg.Owner, cfg.Use) {
		return nil, ErrLimit
	}
	ctx, cancel := context.WithCancel(ctx)
	p := &Path{diag: pathDiag{born: time.Now(), byeSeen: make(chan struct{})}, cfg: cfg, ctx: ctx, cancel: cancel, pending: map[string]*partial{}, received: make(chan message, 128), ready: make(chan struct{}, 1), low: make(chan struct{}, 1), sendMu: make(chan struct{}, 1), closed: make(chan struct{}), confirmation: make(chan struct{})}
	se := webrtc.SettingEngine{}
	se.LoggerFactory = countingLoggerFactory{drops: &p.diag.drops}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	se.SetSCTPMaxMessageSize(maxFrame)
	se.SetSCTPMaxReceiveBufferSize(1 << 20)
	se.SetICEMaxBindingRequests(iceCheckBudget)
	se.SetHostAcceptanceMinWait(settleWait)
	se.SetSrflxAcceptanceMinWait(settleWait)
	se.SetPrflxAcceptanceMinWait(settleWait)
	if cfg.LoopbackOnly {
		se.SetIncludeLoopbackCandidate(true)
		se.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	} else {
		// A peer's own loopback or unspecified address names this computer
		// once it is a destination here; such candidates are never checked.
		se.SetRemoteIPFilter(func(ip net.IP) bool { return !ip.IsLoopback() && !ip.IsUnspecified() && !ip.IsMulticast() })
	}
	if mux := cfg.Port.currentWithStats(&p.diag.sends); mux != nil {
		se.SetICEUDPMux(mux)
	}
	servers := []webrtc.ICEServer{}
	if len(cfg.STUN) > 0 {
		servers = append(servers, webrtc.ICEServer{URLs: cfg.STUN})
	}
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{ICEServers: servers})
	if err != nil {
		cancel()
		cfg.Pool.release(cfg.Peer, cfg.Use)
		return nil, err
	}
	p.pc = pc
	pc.OnDataChannel(func(dc *webrtc.DataChannel) { _ = dc.Close(); p.closeWhy("unexpected_data_channel") })
	pc.OnICEConnectionStateChange(func(s webrtc.ICEConnectionState) { p.diag.ice(s.String()) })
	if sctp := pc.SCTP(); sctp != nil {
		if dtls := sctp.Transport(); dtls != nil {
			if ice := dtls.ICETransport(); ice != nil {
				ice.OnSelectedCandidatePairChange(func(pair *webrtc.ICECandidatePair) {
					p.diag.pairChanged(formatPairTag(pair))
				})
			}
		}
	}
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if !p.valid() {
			return
		}
		if cfg.Candidate != nil {
			if c == nil {
				cfg.Candidate(nil)
			} else {
				v := c.ToJSON()
				cfg.Candidate(&v)
			}
		}
	})
	pc.OnConnectionStateChange(p.onConnectionState)
	for id := uint16(0); id < 2; id++ {
		negotiated, ordered, zero := true, id == 0, uint16(0)
		init := &webrtc.DataChannelInit{ID: &id, Negotiated: &negotiated, Ordered: &ordered}
		if id == 1 {
			init.MaxRetransmits = &zero
		}
		dc, err := pc.CreateDataChannel("remote-agent", init)
		if err != nil {
			p.closeWhy("create_data_channel")
			return nil, err
		}
		name := "dc" + string(rune('0'+id))
		onErr, onClose := name+"_failed", name+"_closed"
		dc.OnError(func(error) { p.closeWhy(onErr) })
		dc.OnClose(func() {
			if id == 0 {
				p.awaitBye()
			}
			p.closeWhy(onClose)
		})
		if id == 0 {
			p.data = dc
			dc.SetBufferedAmountLowThreshold(32 << 10)
			dc.OnBufferedAmountLow(func() {
				select {
				case p.low <- struct{}{}:
				default:
				}
			})
			dc.OnOpen(func() {
				p.diag.open()
				select {
				case p.ready <- struct{}{}:
				default:
				}
			})
			dc.OnMessage(p.receive)
		} else {
			p.probe = dc
			dc.OnMessage(func(m webrtc.DataChannelMessage) {
				p.diag.rx()
				if bye, ok := linkcore.ParseBye(m.Data); ok && !m.IsString {
					p.diag.sayBye(bye)
					return
				}
				// Probe channel accepts only fixed-size opaque echoes, never fragments or
				// commands. Its response cannot amplify a request. Allow echoing once DTLS
				// and the probe channel are open and the path's admission gate is valid,
				// without waiting for the out-of-band Confirm frame: otherwise the peer's
				// first liveness probe frequently races ahead of Confirm and is lost.
				// Business traffic on dc0 still requires businessReady() (post-Confirm).
				if m.IsString || len(m.Data) != 17 || m.Data[0] != 0 {
					return
				}
				if !p.valid() {
					p.diag.probe(false)
					return
				}
				p.diag.probe(true)
				var dc0Buf, dc1Buf uint64
				if p.data != nil {
					dc0Buf = p.data.BufferedAmount()
				}
				dc1Buf = dc.BufferedAmount()
				reply := append([]byte(nil), m.Data...)
				reply[0] = 1
				err := dc.Send(reply)
				if after := dc.BufferedAmount(); after > dc1Buf {
					dc1Buf = after
				}
				if p.data != nil {
					if after := p.data.BufferedAmount(); after > dc0Buf {
						dc0Buf = after
					}
				}
				p.diag.echoSent(err != nil, dc1Buf, dc0Buf)
				// Sample the SCTP window with each echo (once a second at most), not on a timer.
				p.sampleSCTP()
			})
		}
	}
	go func() {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				p.closeWhy("owner_closed")
				return
			case now := <-t.C:
				if !p.valid() {
					p.closeWhy(p.gateReason())
					return
				}
				p.expire(now)
			}
		}
	}()
	return p, nil
}

func (p *Path) onConnectionState(state webrtc.PeerConnectionState) {
	p.diag.conn(state.String())
	if state == webrtc.PeerConnectionStateDisconnected {
		p.mu.Lock()
		if p.ctx.Err() != nil || p.disconnectTimer != nil {
			p.mu.Unlock()
			return
		}
		p.disconnectSeq++
		seq := p.disconnectSeq
		grace := disconnectGrace
		p.disconnectTimer = time.AfterFunc(grace, func() {
			p.mu.Lock()
			if p.disconnectSeq != seq || p.ctx.Err() != nil {
				p.mu.Unlock()
				return
			}
			p.disconnectTimer = nil
			p.mu.Unlock()
			if p.cfg.State != nil {
				p.cfg.State(webrtc.PeerConnectionStateDisconnected)
			}
			p.closeWhy("pc_disconnected")
		})
		p.mu.Unlock()
		return
	}
	p.mu.Lock()
	if p.disconnectTimer != nil {
		p.disconnectTimer.Stop()
		p.disconnectTimer = nil
		p.disconnectSeq++
	}
	p.mu.Unlock()
	if p.cfg.State != nil {
		p.cfg.State(state)
	}
	if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
		p.closeWhy("pc_" + state.String())
	}
}

// awaitBye gives the probe channel a moment to hand over the peer's bye when
// both channels close together, so the log line of this path has it.
func (p *Path) awaitBye() {
	t := time.NewTimer(byeWait)
	defer t.Stop()
	select {
	case <-p.diag.byeSeen:
	case <-p.ctx.Done():
	case <-t.C:
	}
}

// closeWhy closes the path and, if it is the first to do so, records why.
func (p *Path) closeWhy(reason string) {
	p.diag.why(reason)
	p.Close()
}

// gateReason names the gate that made the path invalid.
func (p *Path) gateReason() string {
	if p.ctx.Err() != nil {
		return "owner_closed"
	}
	if p.cfg.Why != nil {
		if r := p.cfg.Why(); r != "" {
			return r
		}
	}
	return "not_allowed"
}
func (p *Path) valid() bool { return p.ctx.Err() == nil && p.cfg.Allow() }
func (p *Path) businessReady() bool {
	p.mu.Lock()
	confirmed := p.confirmed
	p.mu.Unlock()
	return confirmed && p.valid()
}

// Confirm is called only after both SDP hashes and fingerprints have passed the
// authenticated peer signal gate and DTLS has verified the remote certificate.
func (p *Path) Confirm() {
	p.diag.confirm()
	p.mu.Lock()
	p.confirmed = true
	p.mu.Unlock()
	p.confirmOnce.Do(func() { close(p.confirmation) })
}
func (p *Path) Description(offer, restart bool) ([]byte, error) {
	if !p.valid() {
		return nil, ErrClosed
	}
	var s webrtc.SessionDescription
	var err error
	if offer {
		s, err = p.pc.CreateOffer(&webrtc.OfferOptions{ICERestart: restart})
	} else {
		s, err = p.pc.CreateAnswer(nil)
	}
	if err != nil {
		return nil, err
	}
	raw := []byte(s.SDP)
	if err = peerwire.ValidateSDP(raw); err != nil {
		return nil, err
	}
	// Capture the SDK original before gathering starts. Never use or trim the
	// candidate-bearing LocalDescription getter to construct an authenticated SDP.
	if !p.valid() {
		return nil, ErrClosed
	}
	if err = p.pc.SetLocalDescription(s); err != nil {
		return nil, err
	}
	return raw, nil
}
func (p *Path) Remote(raw []byte, offer bool) error {
	if !p.valid() {
		return ErrClosed
	}
	if err := peerwire.ValidateSDP(raw); err != nil {
		return err
	}
	kind := webrtc.SDPTypeAnswer
	if offer {
		kind = webrtc.SDPTypeOffer
	}
	return p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: kind, SDP: string(raw)})
}
func (p *Path) AddCandidate(c webrtc.ICECandidateInit) error {
	if !p.valid() {
		return ErrClosed
	}
	c.Candidate = preferIPv6(c.Candidate)
	return p.pc.AddICECandidate(c)
}
func (p *Path) Read(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, ErrClosed
	case <-p.confirmation:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, ErrClosed
	case m := <-p.received:
		p.cfg.Pool.free(p.cfg.Peer, 1, len(m.data), 1)
		if !p.businessReady() {
			return nil, ErrClosed
		}
		return m.data, nil
	}
}

// reserveWrite accounts for every waiting writer before starting any goroutine.
func (p *Path) reserveWrite(raw []byte) ([]byte, func(), error) {
	if len(raw) == 0 || len(raw) > 1<<20 || !p.businessReady() {
		return nil, nil, ErrClosed
	}
	count := (len(raw) + fragmentPayload - 1) / fragmentPayload
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return nil, nil, ErrClosed
	}
	if !p.cfg.Pool.reserve(p.cfg.Peer, 0, len(raw), count) {
		return nil, nil, ErrLimit
	}
	p.writers.Add(1)
	p.activeWriters++
	return append([]byte(nil), raw...), func() {
		p.cfg.Pool.free(p.cfg.Peer, 0, len(raw), count)
		p.mu.Lock()
		p.activeWriters--
		p.mu.Unlock()
		p.writers.Done()
	}, nil
}
func (p *Path) Write(ctx context.Context, raw []byte) error {
	frozen, release, err := p.reserveWrite(raw)
	if err != nil {
		return err
	}
	defer release()
	return p.write(ctx, frozen)
}

// Done returns a channel closed when the path is canceled or closed.
func (p *Path) Done() <-chan struct{} { return p.ctx.Done() }

// TryWriteLow sends a single-fragment low-priority payload without blocking or
// waiting on channel backpressure. Any busy writer, buffered backlog above
// maxBuffered, pool limit, or oversize payload is dropped immediately.
func (p *Path) TryWriteLow(raw []byte, maxBuffered uint64) bool {
	if len(raw) == 0 || len(raw) > fragmentPayload || !p.businessReady() {
		return false
	}
	if p.data == nil || p.data.ReadyState() != webrtc.DataChannelStateOpen || p.data.BufferedAmount() > maxBuffered {
		return false
	}
	select {
	case p.sendMu <- struct{}{}:
	default:
		return false
	}
	defer func() { <-p.sendMu }()
	if !p.businessReady() || p.data.ReadyState() != webrtc.DataChannelStateOpen || p.data.BufferedAmount() > maxBuffered {
		return false
	}
	frozen, release, err := p.reserveWrite(raw)
	if err != nil {
		return false
	}
	defer release()
	var id [16]byte
	_, _ = rand.Read(id[:])
	hash := sha256.Sum256(frozen)
	frame, err := proto.Marshal(&pb.Fragment{
		MessageId:        id[:],
		Index:            0,
		Count:            1,
		CiphertextLength: uint32(len(frozen)),
		CiphertextSha256: hash[:],
		PathGeneration:   p.cfg.Generation,
		Fragment:         frozen,
	})
	if err != nil || len(frame) > maxFrame {
		return false
	}
	if p.pc != nil {
		if sctp := p.pc.SCTP(); sctp != nil {
			if caps := sctp.GetCapabilities(); caps.MaxMessageSize > 0 && uint32(len(frame)) > caps.MaxMessageSize {
				return false
			}
		}
	}
	if p.data.Send(frame) != nil {
		return false
	}
	p.diag.txFrame(len(frame))
	return true
}

// TryWrite is nonblocking result-path admission. The original deadline and
// process gate are checked again by the physical writer; a slow direct reader
// never occupies the shared result/approval workers.
func (p *Path) TryWrite(raw []byte, deadline time.Time) bool {
	ctx, cancel := context.WithDeadline(p.ctx, deadline)
	frozen, release, err := p.reserveWrite(raw)
	if err != nil {
		cancel()
		return false
	}
	go func() { defer cancel(); defer release(); _ = p.write(ctx, frozen) }()
	return true
}
func (p *Path) write(ctx context.Context, raw []byte) error {
	count := (len(raw) + fragmentPayload - 1) / fragmentPayload
	// One application write per PC. Reservations above include all waiting
	// callers, so waiting for this lock cannot hide an unbounded send queue.
	select {
	case p.sendMu <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-p.ctx.Done():
		return ErrClosed
	}
	defer func() { <-p.sendMu }()
	var id [16]byte
	_, _ = rand.Read(id[:])
	hash := sha256.Sum256(raw)
	for i := 0; i < count; i++ {
		for p.data.ReadyState() != webrtc.DataChannelStateOpen || p.data.BufferedAmount() > 64<<10 {
			if !p.businessReady() {
				return ErrClosed
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-p.ctx.Done():
				return ErrClosed
			case <-p.ready:
			case <-p.low:
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !p.businessReady() {
			return ErrClosed
		}
		frame, err := proto.Marshal(&pb.Fragment{MessageId: id[:], Index: uint32(i), Count: uint32(count), CiphertextLength: uint32(len(raw)), CiphertextSha256: hash[:], PathGeneration: p.cfg.Generation, Fragment: raw[i*fragmentPayload : min(len(raw), (i+1)*fragmentPayload)]})
		if err != nil {
			return err
		}
		if len(frame) > maxFrame {
			return ErrLimit
		}
		if p.pc != nil {
			if sctp := p.pc.SCTP(); sctp != nil {
				if caps := sctp.GetCapabilities(); caps.MaxMessageSize > 0 && uint32(len(frame)) > caps.MaxMessageSize {
					return ErrLimit
				}
			}
		}
		if err = p.data.Send(frame); err != nil {
			return err
		}
		p.diag.txFrame(len(frame))
	}
	return nil
}
func (p *Path) receive(m webrtc.DataChannelMessage) {
	p.diag.rx()
	if !p.valid() || m.IsString || len(m.Data) > maxFrame {
		return
	}
	if err := peerwire.ValidateMessage(m.Data, "Fragment"); err != nil {
		return
	}
	f := &pb.Fragment{}
	if proto.Unmarshal(m.Data, f) != nil || len(f.ProtoReflect().GetUnknown()) > 0 || len(f.MessageId) != 16 || len(f.CiphertextSha256) != 32 || f.PathGeneration != p.cfg.Generation || f.Count == 0 || f.Count > 128 || f.Index >= f.Count || f.CiphertextLength == 0 || f.CiphertextLength > 1<<20 || len(f.Fragment) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return
	}
	key := string(f.MessageId)
	part := p.pending[key]
	if part == nil && f.Count == 1 {
		if len(f.Fragment) != int(f.CiphertextLength) || !p.cfg.Pool.reserve(p.cfg.Peer, 1, len(f.Fragment), 1) {
			return
		}
		raw := f.Fragment
		hash := sha256.Sum256(raw)
		if bytes.Equal(hash[:], f.CiphertextSha256) {
			select {
			case p.received <- message{raw}:
				return
			default:
				p.cfg.Pool.free(p.cfg.Peer, 1, len(raw), 1)
				return
			}
		}
		p.cfg.Pool.free(p.cfg.Peer, 1, len(raw), 1)
		return
	}
	if part == nil {
		part = &partial{count: f.Count, length: f.CiphertextLength, hash: f.CiphertextSha256, parts: map[uint32][]byte{}, deadline: time.Now().Add(5 * time.Second)}
	}
	if part.count != f.Count || part.length != f.CiphertextLength || !bytes.Equal(part.hash, f.CiphertextSha256) {
		return
	}
	if old, ok := part.parts[f.Index]; ok {
		if !bytes.Equal(old, f.Fragment) {
			p.diag.why("fragment_conflict")
			p.cancel()
		}
		return
	}
	if part.held+len(f.Fragment) > int(part.length) || !p.cfg.Pool.reserve(p.cfg.Peer, 1, len(f.Fragment), 1) {
		return
	}
	part.parts[f.Index] = f.Fragment
	part.held += len(f.Fragment)
	part.frames++
	p.pending[key] = part
	if len(part.parts) != int(part.count) {
		return
	}
	delete(p.pending, key)
	if part.held != int(part.length) {
		p.cfg.Pool.free(p.cfg.Peer, 1, part.held, part.frames)
		return
	}
	var raw []byte
	if part.count == 1 {
		raw = part.parts[0]
	} else {
		raw = make([]byte, 0, part.held)
		for i := uint32(0); i < part.count; i++ {
			raw = append(raw, part.parts[i]...)
		}
	}
	hash := sha256.Sum256(raw)
	if bytes.Equal(hash[:], part.hash) {
		if part.frames > 1 {
			p.cfg.Pool.free(p.cfg.Peer, 1, 0, part.frames-1)
		}
		select {
		case p.received <- message{raw}:
			return
		default:
			p.cfg.Pool.free(p.cfg.Peer, 1, len(raw), 1)
			return
		}
	}
	p.cfg.Pool.free(p.cfg.Peer, 1, part.held, part.frames)
}
func (p *Path) drop(key string, part *partial) {
	delete(p.pending, key)
	p.cfg.Pool.free(p.cfg.Peer, 1, part.held, part.frames)
}
func (p *Path) expire(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, part := range p.pending {
		if !now.Before(part.deadline) {
			p.drop(key, part)
		}
	}
}
func (p *Path) sampleSCTP() {
	if p.pc == nil {
		return
	}
	if sctp := p.pc.SCTP(); sctp != nil {
		if st := sctp.Stats(); st.CongestionWindow > 0 {
			p.diag.sampleCwnd(st.CongestionWindow)
		}
	}
}

func (p *Path) snapshotEnd() endSnapshot {
	snap := endSnapshot{sctpSrttMs: -1, pair: "none"}
	if p.probe != nil {
		snap.dc1Buffered = p.probe.BufferedAmount()
	}
	if p.data != nil {
		snap.dc0Buffered = p.data.BufferedAmount()
	}
	if p.pc != nil {
		if sctp := p.pc.SCTP(); sctp != nil {
			st := sctp.Stats()
			snap.sctpSrttMs = srttSecondsToMs(st.SmoothedRoundTripTime)
			snap.sctpCwnd = st.CongestionWindow
			snap.sctpRwnd = st.ReceiverWindow
			p.diag.sampleCwnd(st.CongestionWindow)
			if dtls := sctp.Transport(); dtls != nil {
				if ice := dtls.ICETransport(); ice != nil {
					if pair, err := ice.GetSelectedCandidatePair(); err == nil && pair != nil {
						snap.pair = formatPairTag(pair)
					}
				}
			}
		}
		snap.checks, snap.remotes = summarizeChecks(p.pc.GetStats())
	}
	return snap
}

func (p *Path) Close() {
	p.once.Do(func() {
		p.cancel()
		p.cfg.Port.observePathEnd(&p.diag.sends)
		p.diag.end(p.cfg.Use, p.cfg.Generation, p.cfg.Peer, p.snapshotEnd())
		if p.cfg.Ended != nil {
			p.cfg.Ended()
		}
		p.mu.Lock()
		if p.disconnectTimer != nil {
			p.disconnectTimer.Stop()
			p.disconnectTimer = nil
			p.disconnectSeq++
		}
		for key, part := range p.pending {
			p.drop(key, part)
		}
		// Read competes for these messages without holding p.mu. The last
		// message can disappear at any moment; never wait for another one.
	drain:
		for {
			select {
			case m := <-p.received:
				p.cfg.Pool.free(p.cfg.Peer, 1, len(m.data), 1)
			default:
				break drain
			}
		}
		releaseNow := p.activeWriters == 0
		p.mu.Unlock()
		if releaseNow {
			// Release the pool slot synchronously when no writers remain so an
			// immediate restartPC does not collide with ErrLimit during async
			// pion PeerConnection teardown.
			p.cfg.Pool.release(p.cfg.Peer, p.cfg.Use)
		}
		// Pion callbacks can call Close. Do not wait for that callback from inside
		// PeerConnection.Close; when a write is still in flight, the reservation
		// stays held until writers drain.
		go func() {
			if p.pc != nil {
				_ = p.pc.Close()
			}
			p.writers.Wait()
			if !releaseNow {
				p.cfg.Pool.release(p.cfg.Peer, p.cfg.Use)
			}
			close(p.closed)
		}()
	})
}
func (p *Path) Finish() { p.Close() }

func (p *Path) Wait() { <-p.closed }
