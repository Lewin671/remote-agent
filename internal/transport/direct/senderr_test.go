package direct

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

type fakePacketConn struct {
	local   net.Addr
	writeFn func(dst netip.Addr) error
}

func (f *fakePacketConn) ReadFrom([]byte) (int, net.Addr, error) { return 0, nil, net.ErrClosed }
func (f *fakePacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if err := f.writeFn(addrToNetip(addr)); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (f *fakePacketConn) Close() error                     { return nil }
func (f *fakePacketConn) LocalAddr() net.Addr              { return f.local }
func (f *fakePacketConn) SetDeadline(time.Time) error      { return nil }
func (f *fakePacketConn) SetReadDeadline(time.Time) error  { return nil }
func (f *fakePacketConn) SetWriteDeadline(time.Time) error { return nil }

type fakeAddrPortPacketConn struct {
	*fakePacketConn
}

func (f *fakeAddrPortPacketConn) ReadFromAddrPort([]byte) (int, netip.AddrPort, error) {
	return 0, netip.AddrPort{}, net.ErrClosed
}

func (f *fakeAddrPortPacketConn) WriteToAddrPort(p []byte, addr netip.AddrPort) (int, error) {
	if err := f.writeFn(addr.Addr()); err != nil {
		return 0, err
	}
	return len(p), nil
}

type fakeUDPMux struct {
	conn net.PacketConn
}

func (m *fakeUDPMux) GetConn(string, net.Addr) (net.PacketConn, error) { return m.conn, nil }
func (m *fakeUDPMux) RemoveConnByUfrag(string)                         {}
func (m *fakeUDPMux) GetListenAddresses() []net.Addr                   { return []net.Addr{m.conn.LocalAddr()} }
func (m *fakeUDPMux) Close() error                                     { return nil }

func opHostUnreach() error {
	return &net.OpError{Op: "write", Net: "udp", Err: os.NewSyscallError("sendto", syscall.EHOSTUNREACH)}
}

func TestSendErrCountingAndPacketConnWrappers(t *testing.T) {
	prefixes := []netip.Prefix{
		netip.MustParsePrefix("192.168.1.0/24"),
		netip.MustParsePrefix("2001:db8:1::/64"),
	}
	v4OnLink := netip.MustParseAddr("192.168.1.50")
	v6OnLink := netip.MustParseAddr("2001:db8:1::50")
	v4Public := netip.MustParseAddr("198.51.100.10")
	v6Other := netip.MustParseAddr("2001:db8:99::1")

	base := &fakePacketConn{
		local: &net.UDPAddr{IP: net.ParseIP("192.168.1.10"), Port: DefaultPort},
		writeFn: func(dst netip.Addr) error {
			switch dst {
			case v4OnLink, v6OnLink, v4Public:
				return opHostUnreach()
			case v6Other:
				return syscall.ENOBUFS
			default:
				return nil
			}
		},
	}

	// Plain PacketConn path (WriteTo).
	var stats sendStats
	mux := &countingUDPMux{inner: &fakeUDPMux{conn: base}, stats: &stats, prefixes: prefixes}
	pc, err := mux.GetConn("u1", base.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn: %v", err)
	}
	if _, err := pc.WriteTo([]byte("a"), &net.UDPAddr{IP: v4OnLink.AsSlice(), Port: 5000}); !errors.Is(err, syscall.EHOSTUNREACH) {
		t.Fatalf("expected EHOSTUNREACH on v4 on-link, got %v", err)
	}
	if _, err := pc.WriteTo([]byte("b"), &net.UDPAddr{IP: v6OnLink.AsSlice(), Port: 5000}); !errors.Is(err, syscall.EHOSTUNREACH) {
		t.Fatalf("expected EHOSTUNREACH on v6 on-link, got %v", err)
	}
	if _, err := pc.WriteTo([]byte("c"), &net.UDPAddr{IP: v4Public.AsSlice(), Port: 3478}); !errors.Is(err, syscall.EHOSTUNREACH) {
		t.Fatalf("expected EHOSTUNREACH on v4 public, got %v", err)
	}
	if _, err := pc.WriteTo([]byte("d"), &net.UDPAddr{IP: v6Other.AsSlice(), Port: 5000}); !errors.Is(err, syscall.ENOBUFS) {
		t.Fatalf("expected ENOBUFS on v6 other, got %v", err)
	}
	snap := stats.snapshot()
	if snap.v4Unreach != 2 || snap.v6Unreach != 1 || snap.otherErr != 1 || snap.onLinkUnreach != 2 || snap.onLinkOK != 0 {
		t.Fatalf("unexpected WriteTo sendStats: %+v", snap)
	}

	// AddrPortReaderWriter fast path (WriteToAddrPort).
	var apStats sendStats
	apMux := &countingUDPMux{inner: &fakeUDPMux{conn: &fakeAddrPortPacketConn{fakePacketConn: base}}, stats: &apStats, prefixes: prefixes}
	apConn, err := apMux.GetConn("u2", base.LocalAddr())
	if err != nil {
		t.Fatalf("GetConn addrPort: %v", err)
	}
	rw, ok := apConn.(*countingAddrPortPacketConn)
	if !ok {
		t.Fatalf("expected AddrPortReaderWriter wrapper, got %T", apConn)
	}
	for range 3 {
		_, _ = rw.WriteToAddrPort([]byte("p"), netip.AddrPortFrom(v6OnLink, 5000))
	}
	// Successful on-link sends are counted separately.
	_, _ = rw.WriteToAddrPort([]byte("ok1"), netip.AddrPortFrom(netip.MustParseAddr("192.168.1.1"), 5000))
	_, _ = rw.WriteToAddrPort([]byte("ok2"), netip.AddrPortFrom(netip.MustParseAddr("192.168.1.1"), 5000))
	apSnap := apStats.snapshot()
	if apSnap.v6Unreach != 3 || apSnap.onLinkUnreach != 3 || apSnap.onLinkOK != 2 {
		t.Fatalf("unexpected WriteToAddrPort stats=%+v", apSnap)
	}
}

func TestLocalNetworkTrackerJudgmentAndRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	var warns []string
	newTracker := func(isDarwin bool) *localNetworkTracker {
		return &localNetworkTracker{
			isDarwin: isDarwin,
			now:      func() time.Time { return now },
			warn:     func(msg string, _ ...any) { warns = append(warns, msg) },
		}
	}

	// Non-darwin platforms count errors without setting Denied or warning.
	linuxTracker := newTracker(false)
	if linuxTracker.Observe(sendStatsSnapshot{v4Unreach: 10, onLinkUnreach: 10, onLinkOK: 0}) {
		t.Fatal("non-darwin must not infer macOS Local Network denial")
	}
	if linuxTracker.Denied() || len(warns) != 0 {
		t.Fatalf("non-darwin set denied=%v warns=%d", linuxTracker.Denied(), len(warns))
	}

	// Darwin: below threshold does not trigger.
	macTracker := newTracker(true)
	if macTracker.Observe(sendStatsSnapshot{v4Unreach: localNetworkDeniedMinUnreach - 1, onLinkUnreach: localNetworkDeniedMinUnreach - 1, onLinkOK: 0}) {
		t.Fatal("below threshold must not trigger")
	}
	if macTracker.Denied() || len(warns) != 0 {
		t.Fatalf("below threshold set denied=%v warns=%d", macTracker.Denied(), len(warns))
	}

	// Darwin: hits threshold -> sets Denied and emits 1 WARN, even when replies
	// to peers that reached us first (prflx) still went out on-link.
	if !macTracker.Observe(sendStatsSnapshot{v4Unreach: 2, v6Unreach: 4, onLinkUnreach: 6, onLinkOK: 3}) {
		t.Fatal("expected darwin threshold hit to return true")
	}
	if !macTracker.Denied() || len(warns) != 1 {
		t.Fatalf("expected denied=true and 1 warn, got denied=%v warns=%d", macTracker.Denied(), len(warns))
	}
	if !strings.Contains(warns[0], "Local Network") || !strings.Contains(warns[0], "本地网络") {
		t.Fatalf("expected WARN message to mention Local Network / 本地网络, got %q", warns[0])
	}

	// Within 1h rate limit: still Denied, no second WARN.
	now = now.Add(30 * time.Minute)
	if !macTracker.Observe(sendStatsSnapshot{v6Unreach: 10, onLinkUnreach: 10, onLinkOK: 0}) {
		t.Fatal("expected repeated hit to remain true")
	}
	if !macTracker.Denied() || len(warns) != 1 {
		t.Fatalf("expected rate-limited warns=1, got denied=%v warns=%d", macTracker.Denied(), len(warns))
	}

	// After 1h rate limit window: emits second WARN.
	now = now.Add(31 * time.Minute)
	if !macTracker.Observe(sendStatsSnapshot{v6Unreach: 10, onLinkUnreach: 10, onLinkOK: 0}) {
		t.Fatal("expected hit after cooldown to return true")
	}
	if len(warns) != 2 {
		t.Fatalf("expected second WARN after 1h window, got %d", len(warns))
	}

	// A peer that left the LAN: ARP mostly answers EHOSTDOWN, so refusals that
	// do not outnumber it two to one neither set nor clear Denied.
	fresh := newTracker(true)
	if fresh.Observe(sendStatsSnapshot{v4Unreach: 6, onLinkUnreach: 6, onLinkDown: 40, onLinkOK: 900}) || fresh.Denied() {
		t.Fatal("refusals outnumbered by EHOSTDOWN must not infer denial")
	}

	// A path with a few refusals below the threshold neither sets nor clears.
	if macTracker.Observe(sendStatsSnapshot{onLinkUnreach: 1, onLinkOK: 5}) || !macTracker.Denied() {
		t.Fatal("a path with any on-link refusal must not clear Denied")
	}

	// A path that reached the LAN with no refusal clears Denied.
	if macTracker.Observe(sendStatsSnapshot{onLinkUnreach: 0, onLinkOK: 1}) {
		t.Fatal("on-link success should return false")
	}
	if macTracker.Denied() {
		t.Fatal("expected Denied() to clear after on-link success")
	}
}

func TestPathEndLogIncludesSendErrorFields(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(prev)

	d := pathDiag{born: time.Now()}
	d.sends.v4Unreach.Store(3)
	d.sends.v6Unreach.Store(7)
	d.sends.otherErr.Store(2)
	d.end(1, 1, "peer-1234", endSnapshot{pair: "none", checks: "none", remotes: "none"})

	line := buf.String()
	for _, want := range []string{"send_err_v4_unreach=3", "send_err_v6_unreach=7", "send_err_other=2"} {
		if !strings.Contains(line, want) {
			t.Fatalf("direct path ended log missing %q:\n%s", want, line)
		}
	}
}
