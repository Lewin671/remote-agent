package direct

import (
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pion/ice/v4"
)

// localNetworkDeniedMinUnreach is the minimum number of EHOSTUNREACH send
// errors to on-link LAN destinations in a single path needed to infer that
// macOS Local Network permission is denied. An on-link destination never needs
// a route, so EHOSTUNREACH there is the privacy policy refusing the send (an
// unanswered ARP gives mostly EHOSTDOWN with the odd EHOSTUNREACH, and an
// unanswered NDP gives no error at all, measured on macOS 26). Refusals must
// also outnumber EHOSTDOWN two to one, so a peer that left the Wi-Fi during a
// long path does not count. Successful on-link sends in the
// same path do not cancel it: with the permission off macOS still lets replies
// to peers that reached us first (prflx pairs) go out, while every check the
// daemon starts towards a host candidate fails.
// One 10 s ICE round sends checks every 200 ms (up to iceCheckBudget=50 per
// pair), so 5 filters out 1-2 packet transient ARP/NDP glitches while reliably
// triggering on the first failed LAN round.
const localNetworkDeniedMinUnreach = 5

// localNetworkWarnInterval rate-limits the daemon WARN log for suspected macOS
// Local Network permission denial within one daemon process.
const localNetworkWarnInterval = time.Hour

// sendStatsSnapshot is a point-in-time read of per-path UDP send error counters.
type sendStatsSnapshot struct {
	v4Unreach     int64
	v6Unreach     int64
	otherErr      int64
	onLinkUnreach int64
	onLinkDown    int64
	onLinkOK      int64
}

// sendStats counts UDP send errors by address family and error kind for one
// direct path, plus on-link success/EHOSTUNREACH tallies for macOS Local
// Network permission detection. Aggregate counts only; never stores addresses.
type sendStats struct {
	v4Unreach     atomic.Int64
	v6Unreach     atomic.Int64
	otherErr      atomic.Int64
	onLinkUnreach atomic.Int64
	onLinkDown    atomic.Int64
	onLinkOK      atomic.Int64
}

func (s *sendStats) snapshot() sendStatsSnapshot {
	if s == nil {
		return sendStatsSnapshot{}
	}
	return sendStatsSnapshot{
		v4Unreach:     s.v4Unreach.Load(),
		v6Unreach:     s.v6Unreach.Load(),
		otherErr:      s.otherErr.Load(),
		onLinkUnreach: s.onLinkUnreach.Load(),
		onLinkDown:    s.onLinkDown.Load(),
		onLinkOK:      s.onLinkOK.Load(),
	}
}

func (s *sendStats) record(dst netip.Addr, err error, prefixes []netip.Prefix) {
	if s == nil {
		return
	}
	dst = dst.Unmap()
	onLink := isOnLink(dst, prefixes)
	if err == nil {
		if onLink {
			s.onLinkOK.Add(1)
		}
		return
	}
	if errors.Is(err, syscall.EHOSTUNREACH) {
		switch {
		case dst.Is4():
			s.v4Unreach.Add(1)
		case dst.Is6():
			s.v6Unreach.Add(1)
		default:
			s.otherErr.Add(1)
		}
		if onLink {
			s.onLinkUnreach.Add(1)
		}
		return
	}
	if onLink && errors.Is(err, syscall.EHOSTDOWN) {
		s.onLinkDown.Add(1)
	}
	s.otherErr.Add(1)
}

func isOnLink(dst netip.Addr, prefixes []netip.Prefix) bool {
	if !dst.IsValid() || dst.IsLoopback() || dst.IsMulticast() || dst.IsUnspecified() {
		return false
	}
	if dst.IsLinkLocalUnicast() {
		return true
	}
	for _, p := range prefixes {
		if p.Contains(dst) {
			return true
		}
	}
	return false
}

func addrToNetip(addr net.Addr) netip.Addr {
	if addr == nil {
		return netip.Addr{}
	}
	if u, ok := addr.(*net.UDPAddr); ok {
		if ip, ok := netip.AddrFromSlice(u.IP); ok {
			return ip.Unmap()
		}
	}
	if ap, err := netip.ParseAddrPort(addr.String()); err == nil {
		return ap.Addr().Unmap()
	}
	return netip.Addr{}
}

func localOnLinkPrefixes(loopback bool) []netip.Prefix {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []netip.Prefix
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || (iface.Flags&net.FlagLoopback != 0) != loopback {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			raw := p.Addr()
			ip := raw.Unmap()
			bits := p.Bits()
			if raw.Is4In6() {
				bits -= 96
			}
			if ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsLoopback() != loopback {
				continue
			}
			if bits <= 0 || bits >= ip.BitLen() {
				continue
			}
			out = append(out, netip.PrefixFrom(ip, bits).Masked())
		}
	}
	return out
}

// countingPacketConn wraps a net.PacketConn to record per-path send errors
// without changing wire behavior.
type countingPacketConn struct {
	net.PacketConn
	stats    *sendStats
	prefixes []netip.Prefix
}

func (c *countingPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(p, addr)
	c.stats.record(addrToNetip(addr), err, c.prefixes)
	return n, err
}

// countingAddrPortPacketConn preserves pion/ice's allocation-free
// AddrPortReaderWriter fast path when the underlying PacketConn implements it.
type countingAddrPortPacketConn struct {
	*countingPacketConn
	ap ice.AddrPortReaderWriter
}

func (c *countingAddrPortPacketConn) ReadFromAddrPort(b []byte) (int, netip.AddrPort, error) {
	return c.ap.ReadFromAddrPort(b)
}

func (c *countingAddrPortPacketConn) WriteToAddrPort(p []byte, addr netip.AddrPort) (int, error) {
	n, err := c.ap.WriteToAddrPort(p, addr)
	c.stats.record(addr.Addr(), err, c.prefixes)
	return n, err
}

func wrapPacketConn(conn net.PacketConn, stats *sendStats, prefixes []netip.Prefix) net.PacketConn {
	if conn == nil || stats == nil {
		return conn
	}
	base := &countingPacketConn{PacketConn: conn, stats: stats, prefixes: prefixes}
	if ap, ok := conn.(ice.AddrPortReaderWriter); ok {
		return &countingAddrPortPacketConn{countingPacketConn: base, ap: ap}
	}
	return base
}

// countingUDPMux attaches per-path send error accounting to every PacketConn
// obtained from a shared ice.UDPMux.
type countingUDPMux struct {
	inner    ice.UDPMux
	stats    *sendStats
	prefixes []netip.Prefix
}

func (m *countingUDPMux) GetConn(ufrag string, addr net.Addr) (net.PacketConn, error) {
	conn, err := m.inner.GetConn(ufrag, addr)
	if err != nil {
		return nil, err
	}
	return wrapPacketConn(conn, m.stats, m.prefixes), nil
}

func (m *countingUDPMux) RemoveConnByUfrag(ufrag string) { m.inner.RemoveConnByUfrag(ufrag) }
func (m *countingUDPMux) GetListenAddresses() []net.Addr { return m.inner.GetListenAddresses() }
func (m *countingUDPMux) Close() error                   { return m.inner.Close() }

// localNetworkTracker tracks whether this daemon process appears blocked by
// macOS Local Network privacy permission and rate-limits the WARN log.
type localNetworkTracker struct {
	isDarwin bool
	now      func() time.Time
	warn     func(msg string, args ...any)
	denied   atomic.Bool
	mu       sync.Mutex
	lastWarn time.Time
}

func newLocalNetworkTracker() *localNetworkTracker {
	return &localNetworkTracker{
		isDarwin: runtime.GOOS == "darwin",
		now:      time.Now,
		warn:     slog.Warn,
	}
}

func (t *localNetworkTracker) Denied() bool {
	return t != nil && t.denied.Load()
}

func (t *localNetworkTracker) Clear() {
	if t != nil {
		t.denied.Store(false)
	}
}

// Observe evaluates one path's send summary. Only darwin infers Local Network
// permission denial; other platforms count send errors without setting the
// denied flag or emitting the macOS-specific warning.
func (t *localNetworkTracker) Observe(snap sendStatsSnapshot) bool {
	if t == nil || !t.isDarwin {
		return false
	}
	if snap.onLinkUnreach < localNetworkDeniedMinUnreach || snap.onLinkUnreach < 2*snap.onLinkDown {
		if snap.onLinkUnreach == 0 && snap.onLinkOK > 0 {
			// A path that reached the LAN without a single refusal: the
			// permission is on (again).
			t.denied.Store(false)
		}
		return false
	}
	t.denied.Store(true)
	t.mu.Lock()
	now := t.now()
	shouldWarn := t.lastWarn.IsZero() || now.Sub(t.lastWarn) >= localNetworkWarnInterval
	if shouldWarn {
		t.lastWarn = now
	}
	t.mu.Unlock()
	if shouldWarn && t.warn != nil {
		t.warn("direct UDP sends to local network failed with EHOSTUNREACH; on macOS enable remote-agent in System Settings -> Privacy & Security -> Local Network (系统设置 → 隐私与安全性 → 本地网络)",
			"send_err_v4_unreach", snap.v4Unreach,
			"send_err_v6_unreach", snap.v6Unreach,
			"send_err_on_link_unreach", snap.onLinkUnreach,
		)
	}
	return true
}
