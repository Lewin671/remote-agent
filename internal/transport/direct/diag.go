package direct

import (
	"log/slog"
	"math"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/pion/webrtc/v4"
)

// pathDiag keeps what is needed to say, once, how a path ended: the first
// reason given and when each stage was reached, in milliseconds after the path
// was made. Only fixed words and small counts; never an address, SDP, ICE
// credential or payload. One log line per path, so the volume is bounded by
// the number of paths, which the pool and the retry back-off already bound.
type pathDiag struct {
	born                       time.Time
	reasonOnce                 sync.Once
	reason                     string
	iceMs, dtlsMs, openMs, cfm atomic.Int64  // 0 = not reached, else ms+1
	probeMs                    atomic.Int64  // first probe from the peer, ms+1
	echoed, unready            atomic.Int64  // probes answered / dropped because the path was no longer valid
	echoSendErr                atomic.Int64  // dc1 echo Send errors
	dc1BufMax, dc0BufMax       atomic.Uint64 // max buffered bytes seen on dc1/dc0 when sending an echo
	cwndMin                    atomic.Uint64 // minimum positive SCTP cwnd observed during lifetime (0 = none)
	txFrames, txBytes          atomic.Int64  // confirmed dc0 frames and bytes sent by daemon
	lastRxMs                   atomic.Int64  // last DataChannel rx from peer, ms+1 (0 = never)
	pairChanges                atomic.Int64  // OnSelectedCandidatePairChange count
	pairTag                    atomic.Value  // last selected pair tag (e.g. v6host-v6prflx)
	iceState, connState        atomic.Value  // last state word
	drops                      iceDrops      // ICE messages Pion discarded, by kind
	sends                      sendStats     // UDP send errors on this path's muxed sockets
	byeOnce                    sync.Once
	byeSeen                    chan struct{} // closed once bye is set
	bye                        linkcore.Bye  // the peer's own account of why it closed; for the log only
}

type endSnapshot struct {
	dc1Buffered uint64
	dc0Buffered uint64
	sctpSrttMs  int64
	sctpCwnd    uint32
	sctpRwnd    uint32
	pair        string
	checks      string // per pair kind: pairs, succeeded, our checks sent/answered, peer checks received/answered
	remotes     string // remote candidates by kind, signalled and learned (prflx)
}

func atomicMaxUint64(dst *atomic.Uint64, v uint64) {
	for {
		cur := dst.Load()
		if v <= cur {
			return
		}
		if dst.CompareAndSwap(cur, v) {
			return
		}
	}
}

func atomicMinPosUint64(dst *atomic.Uint64, v uint64) {
	if v == 0 {
		return
	}
	for {
		cur := dst.Load()
		if cur != 0 && v >= cur {
			return
		}
		if dst.CompareAndSwap(cur, v) {
			return
		}
	}
}

func formatCandTag(c *webrtc.ICECandidate) string {
	if c == nil {
		return "none"
	}
	return candTag(c.Address, c.Typ)
}

// candTag names a candidate by address family and type only (e.g. v6host).
func candTag(address string, t webrtc.ICECandidateType) string {
	addr := strings.TrimSpace(address)
	if i := strings.IndexByte(addr, '%'); i >= 0 {
		addr = addr[:i]
	}
	fam := "unk"
	if ip := net.ParseIP(addr); ip != nil {
		if ip.To4() != nil {
			fam = "v4"
		} else {
			fam = "v6"
		}
	} else if strings.Contains(addr, ":") {
		fam = "v6"
	}
	var typ string
	switch t {
	case webrtc.ICECandidateTypeHost:
		typ = "host"
	case webrtc.ICECandidateTypeSrflx:
		typ = "srflx"
	case webrtc.ICECandidateTypePrflx:
		typ = "prflx"
	case webrtc.ICECandidateTypeRelay:
		typ = "relay"
	default:
		typ = "other"
	}
	return fam + typ
}

// summarizeChecks folds the ICE stats into one word per candidate-pair kind,
// "kind:pairs/succeeded/sent>answered/received>answered", and counts the
// remote candidates by kind. Sent>answered is this side's checks and the
// responses it accepted; received>answered is the peer's checks and this
// side's responses. Kinds and counts only, never an address.
func summarizeChecks(report webrtc.StatsReport) (checks, remotes string) {
	tags := map[string]string{}
	remoteKinds := map[string]int{}
	for _, st := range report {
		if c, ok := st.(webrtc.ICECandidateStats); ok {
			tag := candTag(c.IP, c.CandidateType)
			tags[c.ID] = tag
			if c.Type == webrtc.StatsTypeRemoteCandidate {
				remoteKinds[tag]++
			}
		}
	}
	type agg struct{ pairs, ok, tx, txOK, rx, rxOK uint64 }
	kinds := map[string]*agg{}
	for _, st := range report {
		ps, ok := st.(webrtc.ICECandidatePairStats)
		if !ok {
			continue
		}
		local, remote := tags[ps.LocalCandidateID], tags[ps.RemoteCandidateID]
		if local == "" {
			local = "none"
		}
		if remote == "" {
			remote = "none"
		}
		key := local + "-" + remote
		a := kinds[key]
		if a == nil {
			a = &agg{}
			kinds[key] = a
		}
		a.pairs++
		if ps.State == webrtc.StatsICECandidatePairStateSucceeded {
			a.ok++
		}
		a.tx += ps.RequestsSent
		a.txOK += ps.ResponsesReceived
		a.rx += ps.RequestsReceived
		a.rxOK += ps.ResponsesSent
	}
	var parts []string
	for key, a := range kinds {
		n := func(v uint64) string { return strconv.FormatUint(v, 10) }
		parts = append(parts, key+":"+n(a.pairs)+"/"+n(a.ok)+"/"+n(a.tx)+">"+n(a.txOK)+"/"+n(a.rx)+">"+n(a.rxOK))
	}
	sort.Strings(parts)
	var rk []string
	for tag, n := range remoteKinds {
		rk = append(rk, tag+":"+strconv.Itoa(n))
	}
	sort.Strings(rk)
	if len(parts) == 0 {
		parts = []string{"none"}
	}
	if len(rk) == 0 {
		rk = []string{"none"}
	}
	return strings.Join(parts, " "), strings.Join(rk, " ")
}

func formatPairTag(pair *webrtc.ICECandidatePair) string {
	if pair == nil || (pair.Local == nil && pair.Remote == nil) {
		return "none"
	}
	return formatCandTag(pair.Local) + "-" + formatCandTag(pair.Remote)
}

func (d *pathDiag) since() int64      { return time.Since(d.born).Milliseconds() + 1 }
func (d *pathDiag) why(reason string) { d.reasonOnce.Do(func() { d.reason = reason }) }
func (d *pathDiag) ice(state string) {
	d.iceState.Store(state)
	if state == "connected" || state == "completed" {
		d.iceMs.CompareAndSwap(0, d.since())
	}
}
func (d *pathDiag) conn(state string) {
	d.connState.Store(state)
	if state == "connected" {
		d.dtlsMs.CompareAndSwap(0, d.since())
	}
}
func (d *pathDiag) probe(answered bool) {
	d.probeMs.CompareAndSwap(0, d.since())
	if answered {
		d.echoed.Add(1)
	} else {
		d.unready.Add(1)
	}
}
func (d *pathDiag) echoSent(failed bool, dc1Buf, dc0Buf uint64) {
	if failed {
		d.echoSendErr.Add(1)
	}
	atomicMaxUint64(&d.dc1BufMax, dc1Buf)
	atomicMaxUint64(&d.dc0BufMax, dc0Buf)
}
func (d *pathDiag) sampleCwnd(cwnd uint32) {
	if cwnd > 0 {
		atomicMinPosUint64(&d.cwndMin, uint64(cwnd))
	}
}
func (d *pathDiag) txFrame(n int) {
	d.txFrames.Add(1)
	if n > 0 {
		d.txBytes.Add(int64(n))
	}
}
func (d *pathDiag) sayBye(b linkcore.Bye) {
	d.byeOnce.Do(func() {
		d.bye = b
		close(d.byeSeen)
	})
}

// byeArgs is the peer's bye for the log line, or "none".
func (d *pathDiag) byeArgs() []any {
	select {
	case <-d.byeSeen:
		b := d.bye
		return []any{"peer_reason", b.Reason.String(), "peer_echoed", b.Echoed, "peer_late", b.Late,
			"peer_echo_max_ms", b.EchoMaxMs, "peer_last_echo_ms", b.LastEchoMs}
	default:
		return []any{"peer_reason", "none"}
	}
}
func (d *pathDiag) rx() {
	d.lastRxMs.Store(d.since())
}
func (d *pathDiag) pairChanged(tag string) {
	d.pairChanges.Add(1)
	if tag != "" {
		d.pairTag.Store(tag)
	}
}
func shortPeerID(id string) string {
	if len(id) <= 4 {
		return id
	}
	return "…" + id[len(id)-4:]
}

func (d *pathDiag) open()    { d.openMs.CompareAndSwap(0, d.since()) }
func (d *pathDiag) confirm() { d.cfm.CompareAndSwap(0, d.since()) }
func (d *pathDiag) end(use, generation uint64, peer string, snap endSnapshot) {
	d.why("closed_by_owner")
	word := func(v *atomic.Value) string {
		if s, ok := v.Load().(string); ok {
			return s
		}
		return "none"
	}
	endSince := d.since()
	lastRxAgo := int64(-1)
	if last := d.lastRxMs.Load(); last > 0 {
		lastRxAgo = max(0, endSince-last)
	}
	pair := snap.pair
	if pair == "" || pair == "none" {
		if prev := word(&d.pairTag); prev != "none" {
			pair = prev
		} else {
			pair = "none"
		}
	}
	slog.Info("direct path ended", append([]any{"peer", shortPeerID(peer), "use", use, "generation", generation, "reason", d.reason, "at_ms", endSince - 1,
		"ice_ms", d.iceMs.Load() - 1, "dtls_ms", d.dtlsMs.Load() - 1, "channel_ms", d.openMs.Load() - 1, "confirm_ms", d.cfm.Load() - 1,
		"probe_ms", d.probeMs.Load() - 1, "probes_echoed", d.echoed.Load(), "probes_unready", d.unready.Load(),
		"ice", word(&d.iceState), "conn", word(&d.connState),
		"echo_send_err", d.echoSendErr.Load(),
		"dc1_buffered", snap.dc1Buffered, "dc0_buffered", snap.dc0Buffered,
		"dc1_buffered_max", d.dc1BufMax.Load(), "dc0_buffered_max", d.dc0BufMax.Load(),
		"sctp_srtt_ms", snap.sctpSrttMs, "sctp_cwnd", snap.sctpCwnd, "sctp_rwnd", snap.sctpRwnd,
		"sctp_cwnd_min", uint32(d.cwndMin.Load()),
		"dc0_tx_frames", d.txFrames.Load(), "dc0_tx_bytes", d.txBytes.Load(),
		"last_rx_ms", lastRxAgo, "pair", pair, "pair_changes", d.pairChanges.Load(),
		"checks", snap.checks, "remotes", snap.remotes,
		"drop_unknown_src", d.drops.unknownSrc.Load(), "drop_asym", d.drops.asym.Load(),
		"drop_bad_resp", d.drops.badResp.Load(), "drop_unknown_tx", d.drops.unknownTx.Load(),
		"drop_bad_req", d.drops.badReq.Load(), "role_conflict", d.drops.roleConflict.Load(),
		"send_err_v4_unreach", d.sends.v4Unreach.Load(), "send_err_v6_unreach", d.sends.v6Unreach.Load(),
		"send_err_other", d.sends.otherErr.Load()}, d.byeArgs()...)...)
}

func srttSecondsToMs(sec float64) int64 {
	if sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		return -1
	}
	return int64(math.Round(sec * 1000))
}
