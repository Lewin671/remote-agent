// Package connquality stores device-local 14-day connection quality aggregates.
// Only numeric counters, 8-bucket histograms, and allowlisted pair keys enter storage.
package connquality

import (
	"encoding/json"
	"strings"
)

const (
	SchemaVersion    = 1
	MaxDays          = 14
	MaxJSONBytes     = 32 * 1024
	MaxPairKeys      = 16
	OtherKey         = "other"
	NumBuckets       = 8
	MsPerDay         = 86_400_000
	RelayReasonBase  = 10
	DirectFailBase   = 17
	RelayReasonNames = "unspecified|disconnected|policy_violation|timeout|unresolved_host|backlog_overflow|transport_error"
	FailKeyNames     = "no_reply|no_stun|nat_ice|ipv6_silent|dtls_dc|signal_block|other"
)

type (
	Counter     uint8
	LatencyKind uint8
)

const (
	CntRelayDrop Counter = iota + 1
	CntRelaySuspect
	CntFgInstant
	CntDirectOK
	CntDirectLost
	CntApprDirect
	CntApprRelay
	CntApprFail
	CntApprUnknown
	numCounters = 23
)

const (
	LatRelayRecovery LatencyKind = iota + 1
	LatFgResume
	LatNetRecovery
	LatDirectEstablish
	LatApprovalRTT
	numLats = int(LatApprovalRTT)
)

type Event struct {
	C    [3]Counter
	Lat  LatencyKind
	Ms   int64
	Pair string
}

type DayRecord struct {
	Day int64               `json:"d"`
	C   [numCounters]uint32 `json:"c,omitzero"`
	H   [numLats][8]uint32  `json:"h,omitzero"`
	M   [numLats]uint32     `json:"m,omitzero"`
	P   map[string]int      `json:"p,omitempty"`
}

type Store struct {
	V    int         `json:"v"`
	Days []DayRecord `json:"days,omitempty"`
}

func PipeNth(list string, idx int, def string) string {
	for s := list; idx >= 0; idx-- {
		h, rest, ok := strings.Cut(s, "|")
		if idx == 0 {
			return h
		}
		if !ok {
			return def
		}
		s = rest
	}
	return def
}

func HistSummary(h [NumBuckets]uint32) (total, p50, p95 int) {
	for _, c := range h {
		total += int(c)
	}
	if total == 0 {
		return 0, -1, -1
	}
	t50, t95, acc := max(1, (total*50+99)/100), max(1, (total*95+99)/100), 0
	p50, p95 = NumBuckets-1, NumBuckets-1
	for i, c := range h {
		acc += int(c)
		if p50 == NumBuckets-1 && acc >= t50 {
			p50 = i
		}
		if acc >= t95 {
			return total, p50, i
		}
	}
	return total, p50, p95
}

func (s *Store) Record(unixMs int64, ev Event) {
	if s == nil || unixMs <= 0 {
		return
	}
	day := unixMs / MsPerDay
	d := s.findDay(day)
	if d == nil {
		s.Days = append(s.Days, DayRecord{Day: day})
		s.Prune(unixMs)
		if d = s.findDay(day); d == nil {
			return
		}
	}
	for _, c := range ev.C {
		if c > 0 && int(c) <= numCounters {
			d.C[c-1]++
		}
	}
	if ev.Lat > 0 && int(ev.Lat) <= numLats {
		b := [7]uint32{500, 1000, 2000, 5000, 10000, 30000, 60000}
		if ev.Lat == LatApprovalRTT {
			b = [7]uint32{200, 500, 1000, 2000, 5000, 10000, 30000}
		}
		v, bi := uint32(min(max(int64(0), ev.Ms), int64(^uint32(0)))), 7
		for i, lim := range b {
			if v <= lim {
				bi = i
				break
			}
		}
		d.H[ev.Lat-1][bi]++
		d.M[ev.Lat-1] = max(d.M[ev.Lat-1], v)
	}
	if ev.Pair != "" {
		k := ev.Pair
		if !validPair(k) {
			k = OtherKey
		}
		d.P = addPair(d.P, k, 1)
	}
}

func (s *Store) Prune(nowMs int64) {
	if s == nil || len(s.Days) == 0 {
		return
	}
	for i := 1; i < len(s.Days); i++ {
		cur, j := s.Days[i], i-1
		for ; j >= 0 && s.Days[j].Day > cur.Day; j-- {
			s.Days[j+1] = s.Days[j]
		}
		s.Days[j+1] = cur
	}
	if nowMs > 0 {
		cutoff, n := nowMs/MsPerDay-(MaxDays-1), 0
		for _, d := range s.Days {
			if d.Day >= cutoff {
				s.Days[n], n = d, n+1
			}
		}
		s.Days = s.Days[:n]
	}
	if len(s.Days) > MaxDays {
		s.Days = append([]DayRecord(nil), s.Days[len(s.Days)-MaxDays:]...)
	}
}

func (s *Store) Merge(other *Store, nowMs int64) {
	if s == nil || other == nil {
		return
	}
	for i := range other.Days {
		src := &other.Days[i]
		dst := s.findDay(src.Day)
		if dst == nil {
			s.Days = append(s.Days, DayRecord{Day: src.Day})
			dst = &s.Days[len(s.Days)-1]
		}
		addDay(dst, src)
	}
	s.Prune(nowMs)
}

func (s *Store) Aggregate() (tot DayRecord, days int) {
	if s != nil {
		for i := range s.Days {
			addDay(&tot, &s.Days[i])
		}
		days = len(s.Days)
	}
	return tot, days
}

func (s *Store) Encode() ([]byte, bool) {
	if s == nil {
		return nil, false
	}
	s.V = SchemaVersion
	s.Prune(0)
	for {
		raw, err := json.Marshal(s)
		if err != nil {
			return nil, false
		}
		if len(raw) <= MaxJSONBytes {
			return raw, true
		}
		if len(s.Days) <= 1 {
			return nil, false
		}
		s.Days = s.Days[1:]
	}
}

func Decode(raw []byte, nowMs int64) (*Store, bool) {
	if len(raw) == 0 {
		return &Store{V: SchemaVersion}, true
	}
	var s Store
	if len(raw) > MaxJSONBytes || json.Unmarshal(raw, &s) != nil || s.V != SchemaVersion {
		return nil, false
	}
	for i := range s.Days {
		d := &s.Days[i]
		if d.Day < 0 || len(d.P) > MaxPairKeys {
			return nil, false
		}
		for j := 0; j < i; j++ {
			if s.Days[j].Day == d.Day {
				return nil, false
			}
		}
		for k, v := range d.P {
			if v < 0 || !validPair(k) {
				return nil, false
			}
		}
	}
	s.Prune(nowMs)
	return &s, true
}

func (s *Store) findDay(day int64) *DayRecord {
	for i := range s.Days {
		if s.Days[i].Day == day {
			return &s.Days[i]
		}
	}
	return nil
}

func validPair(k string) bool {
	if k == OtherKey {
		return true
	}
	l, r, ok := strings.Cut(k, "->")
	if !ok {
		return false
	}
	for _, tok := range [2]string{l, r} {
		t, f, ok := strings.Cut(tok, "_")
		if !ok || strings.Contains(tok, "|") || !strings.Contains("|host|srflx|prflx|relay|other|", "|"+t+"|") || !strings.Contains("|v4|v6|other|", "|"+f+"|") {
			return false
		}
	}
	return true
}

func addDay(dst, src *DayRecord) {
	for i := range dst.C {
		dst.C[i] += src.C[i]
	}
	for i := range dst.H {
		for b := range dst.H[i] {
			dst.H[i][b] += src.H[i][b]
		}
		dst.M[i] = max(dst.M[i], src.M[i])
	}
	for k, v := range src.P {
		dst.P = addPair(dst.P, k, v)
	}
}

//go:noinline
func addPair(m map[string]int, key string, delta int) map[string]int {
	if delta <= 0 {
		return m
	}
	if m == nil {
		m = make(map[string]int, 4)
	}
	if key != OtherKey {
		if _, ok := m[key]; !ok {
			n := len(m)
			if _, hasOther := m[OtherKey]; hasOther {
				n--
			}
			if n >= MaxPairKeys-1 {
				key = OtherKey
			}
		}
	}
	m[key] += delta
	return m
}
