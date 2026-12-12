package direct

import (
	"context"
	"crypto/rand"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/shared/peerwire"
	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

// A pair that only ever gathers host candidates, as a computer with a public
// address and no NAT does, and as every pair does when STUN cannot be reached:
// no server-reflexive candidate exists, and the session must still hand the
// path over. A connected transport plus the peer's confirmation is the proof.
func TestHostOnlyPairIsHandedOverWithoutAnyServerReflexiveCandidate(t *testing.T) {
	if addrs, err := localAddrs(false); err != nil || len(addrs) == 0 {
		t.Skip("no routable local address on this machine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a, b := identity(t, 1), identity(t, 2)
	codec := testCodec(t)
	clock := newTestClock()
	connection := make([]byte, 16)
	_, _ = rand.Read(connection)
	slots := [2]*peerSlot{newPeerSlot(), newPeerSlot()}
	ready := make(chan uint64, 4)
	deadline := clock.Ms() + 10000
	// No STUN server and no loopback filter: host candidates only.
	cfg := func(self *Identity, other peerwire.Public, which int) SessionConfig {
		return SessionConfig{Self: self, Peer: other.Member(), Codec: codec, Connection: connection, Deadline: deadline, Pool: NewPool(8), Allow: func() bool { return true }, Now: clock.Now,
			Ready: func(use uint64, _ *Path) { ready <- use },
			Send:  func(out Outbound) bool { return slots[1-which].deliver(ctx, out.Raw) }}
	}
	sb, err := NewSession(ctx, cfg(b, a.Public(), 1), false)
	if err != nil {
		t.Fatal(err)
	}
	slots[1].publish(sb)
	defer func() { sb.Close(); sb.Wait() }()
	sa, err := NewSession(ctx, cfg(a, b.Public(), 0), true)
	if err != nil {
		t.Fatal(err)
	}
	slots[0].publish(sa)
	defer func() { sa.Close(); sa.Wait() }()
	for n := 0; n < 4; n++ {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatalf("a host-only pair was never handed over: %d of 4 paths ready", n)
		}
	}
}

// firewalledConn stands for a peer behind a stateful firewall: packets from an
// address are dropped until the peer has sent to it.
type firewalledConn struct {
	*net.UDPConn
	mu      sync.Mutex
	opened  map[string]bool
	drops   int
	dropped chan int
}

func (c *firewalledConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.UDPConn.ReadFrom(b)
		if err != nil {
			return n, addr, err
		}
		c.mu.Lock()
		open := c.opened[addr.String()]
		if !open {
			c.drops++
			select {
			case c.dropped <- c.drops:
			default:
			}
		}
		c.mu.Unlock()
		if open {
			return n, addr, nil
		}
	}
}

func (c *firewalledConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	c.mu.Lock()
	c.opened[addr.String()] = true
	c.mu.Unlock()
	return c.UDPConn.WriteTo(b, addr)
}

// The computer offers, so its Pion is the controlling side and the only one
// that can nominate. Its first checks are dropped by the firewall in front of
// the peer, which starts checking only after Pion's default budget of checks on
// the pair is spent. Pion never re-checks a pair it has given up, so with that
// budget the peer's checks succeed, no nomination follows, and both sides sit
// in checking until the round ends (seen with a phone over IPv6).
func TestComputerNominatesPeerWhoseFirewallOpensLate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	candidates := make(chan *webrtc.ICECandidateInit, 65)
	computer, err := New(ctx, Config{Use: 1, Owner: "test", Peer: "phone", Generation: 1, Pool: NewPool(8), Allow: func() bool { return true }, LoopbackOnly: true, Candidate: func(c *webrtc.ICECandidateInit) { candidates <- c }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { computer.Close(); computer.Wait() })

	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	firewall := &firewalledConn{UDPConn: raw, opened: map[string]bool{}, dropped: make(chan int, 1)}
	mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: firewall})
	t.Cleanup(func() { _ = mux.Close() })
	se := webrtc.SettingEngine{}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetIncludeLoopbackCandidate(true)
	se.SetICEUDPMux(mux)
	phone, err := webrtc.NewAPI(webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = phone.Close() })
	connected := make(chan struct{})
	var once sync.Once
	phone.OnICEConnectionStateChange(func(s webrtc.ICEConnectionState) {
		if s == webrtc.ICEConnectionStateConnected {
			once.Do(func() { close(connected) })
		}
	})
	phone.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			_ = computer.AddCandidate(c.ToJSON())
		}
	})

	offer, err := computer.Description(true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = phone.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: string(offer)}); err != nil {
		t.Fatal(err)
	}
	answer, err := phone.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = computer.Remote([]byte(answer.SDP), false); err != nil {
		t.Fatal(err)
	}
	if err = phone.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}

	// Pion's default budget is 7 checks after the first; wait until all 8 have
	// been dropped before the phone learns where to check.
	for drops := 0; drops < 8; {
		select {
		case drops = <-firewall.dropped:
		case <-ctx.Done():
			t.Fatal("the computer never checked the phone")
		}
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-candidates:
				if c == nil {
					return
				}
				_ = phone.AddICECandidate(*c)
			}
		}
	}()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal("the computer never nominated a pair after the phone's checks got through")
	}
}

// lateConn stands for the peer's IPv6 socket in the round that prompted the
// rule: nothing arrives on it until open is closed.
type lateConn struct {
	*net.UDPConn
	open chan struct{}
}

func (c *lateConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.UDPConn.ReadFrom(b)
		if err != nil {
			return n, addr, err
		}
		select {
		case <-c.open:
			return n, addr, nil
		default:
		}
	}
}

// answeredConn reports the first Binding success response written on it.
type answeredConn struct {
	*net.UDPConn
	once     sync.Once
	answered func()
}

func (c *answeredConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	n, err := c.UDPConn.WriteTo(b, addr)
	if len(b) >= 2 && b[0] == 0x01 && b[1] == 0x01 {
		c.once.Do(c.answered)
	}
	return n, err
}

func TestPreferIPv6LowersOnlyRemoteIPv4Candidates(t *testing.T) {
	priority := func(line string) uint64 {
		v, err := strconv.ParseUint(strings.Split(preferIPv6(line), " ")[3], 10, 32)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		return v
	}
	// What a libwebrtc phone sends for its Wi-Fi addresses, and the priority
	// its checks carry for a peer-reflexive IPv6 candidate.
	host4 := "candidate:1 1 udp 2122260223 192.168.1.20 40000 typ host generation 0"
	srflx4 := "candidate:2 1 udp 1686052607 203.0.113.9 40000 typ srflx raddr 192.168.1.20 rport 40000"
	relay4 := "candidate:3 1 udp 41885439 203.0.113.10 50000 typ relay raddr 203.0.113.9 rport 40000"
	host6 := "candidate:4 1 udp 2122262783 2001:db8::20 40001 typ host generation 0"
	const prflx6, srflx6 = 110<<24 | 0x9fff, 100 << 24
	if p := priority(host4); p >= srflx6 || p >= prflx6 || p <= priority(srflx4) || priority(srflx4) <= priority(relay4) {
		t.Fatalf("IPv4 order: host %d srflx %d relay %d", p, priority(srflx4), priority(relay4))
	}
	for _, same := range []string{host6, relay4, "candidate:5 1 udp 2122260223 4f1c0d2e.local 40000 typ host", "candidate:6 1 udp x 192.168.1.20 40000 typ host", "candidate:7 1 udp 2122260223 192.168.1.20"} {
		if got := preferIPv6(same); got != same {
			t.Fatalf("changed %q to %q", same, got)
		}
	}
}

// The round that prompted settleWait and preferIPv6: the peer's IPv4 address
// answers the computer's first check, its IPv6 one a moment later and only as
// a peer-reflexive candidate. Taking the first reply, or ranking by candidate
// type, nominated IPv4 for good while the peer went on sending on IPv6.
func TestComputerNominatesIPv6ThoughIPv4AnswersFirst(t *testing.T) {
	raw6, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback})
	if err != nil {
		t.Skip("no IPv6 loopback on this machine")
	}
	raw4, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	prev := settleWait
	settleWait = 2 * time.Second
	t.Cleanup(func() { settleWait = prev })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	open := make(chan struct{})
	mux4 := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: &answeredConn{UDPConn: raw4, answered: func() { close(open) }}})
	mux6 := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: &lateConn{UDPConn: raw6, open: open}})
	t.Cleanup(func() { _ = mux4.Close(); _ = mux6.Close() })
	se := webrtc.SettingEngine{}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	se.SetIncludeLoopbackCandidate(true)
	se.SetICEUDPMux(ice.NewMultiUDPMuxDefault(mux4, mux6))
	phone, err := webrtc.NewAPI(webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = phone.Close() })
	// Pion gathers no host candidate on ::1 by itself; the shared port does.
	port := NewPortMux(0, true)
	t.Cleanup(port.Close)
	// Held until the computer has the phone's IPv4 candidate, so the phone
	// cannot check before that: a pair first learned from the peer's check
	// keeps its peer-reflexive priority when the candidate arrives later, and
	// between two Pion agents, which rank both families alike, that is a tie.
	candidates := make(chan *webrtc.ICECandidateInit, 65)
	gathered := make(chan struct{})
	computer, err := New(ctx, Config{Use: 1, Owner: "test", Peer: "phone", Generation: 1, Pool: NewPool(8), Allow: func() bool { return true }, LoopbackOnly: true, Port: port, Candidate: func(c *webrtc.ICECandidateInit) { candidates <- c }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { computer.Close(); computer.Wait() })
	selected := make(chan struct{})
	var once sync.Once
	phone.OnICEConnectionStateChange(func(s webrtc.ICEConnectionState) {
		if s == webrtc.ICEConnectionStateConnected {
			once.Do(func() { close(selected) })
		}
	})
	// The phone's IPv6 candidate is withheld, as when its packets leave from
	// another address than the one it advertises: the computer learns the
	// IPv6 pair from the phone's checks alone, as a peer-reflexive candidate
	// that ranks below the IPv4 host one.
	phone.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			close(gathered)
		} else if !strings.Contains(c.Address, ":") {
			_ = computer.AddCandidate(c.ToJSON())
		}
	})

	offer, err := computer.Description(true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = phone.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: string(offer)}); err != nil {
		t.Fatal(err)
	}
	answer, err := phone.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = computer.Remote([]byte(answer.SDP), false); err != nil {
		t.Fatal(err)
	}
	if err = phone.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-gathered:
		}
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-candidates:
				if c == nil {
					return
				}
				if err := phone.AddICECandidate(*c); err != nil {
					t.Errorf("the phone refused a candidate: %v", err)
				}
			}
		}
	}()
	// The phone follows the computer's nomination, so its transport connects
	// on the pair the computer chose.
	select {
	case <-selected:
	case <-ctx.Done():
		t.Fatal("the computer never nominated a pair")
	}
	select {
	case <-open:
	default:
		t.Fatal("a pair was nominated before the IPv4 one had answered")
	}
	pair, err := phone.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil {
		t.Fatalf("no selected pair on the phone: %v", err)
	}
	if got := formatPairTag(pair); got != "v6host-v6host" {
		t.Fatalf("nominated %s, want the IPv6 pair", got)
	}
}
