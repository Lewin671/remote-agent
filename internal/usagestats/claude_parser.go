package usagestats

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

type claudeLine struct {
	Type       string    `json:"type"`
	Timestamp  time.Time `json:"timestamp"`
	UUID       string    `json:"uuid"`
	ParentUUID string    `json:"parentUuid"`
	RequestID  string    `json:"requestId"`
	// ThinkingDurationMs is set on a thinking block's line, which Claude Code
	// writes when the block completes; subtracting it gives the block's start.
	ThinkingDurationMs *int64 `json:"thinkingDurationMs"`
	Message            *struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
		} `json:"content"`
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			Output        int64 `json:"output_tokens"`
			OutputDetails *struct {
				ThinkingTokens int64 `json:"thinking_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	} `json:"message"`
}

// claudeAgg accumulates the lines of one API request. One request spans several
// transcript lines (one per content block), so its totals are only final once
// the last of them has been read.
type claudeAgg struct {
	key       string
	model     string
	seq       int
	touched   bool
	uncached  uint64
	cacheRead uint64
	cacheWrt  uint64
	output    uint64
	reasoning uint64
	tReq      int64
	tFirst    int64
	tEnd      int64
	// firstThinkMs is the thinking duration of the earliest block, or -1
	// when that block is not a timed thinking block.
	firstThinkMs int64
}

// claudeState is the resumable state of parsing one Claude transcript. A
// request's start time is correlated from earlier records (uuidTS,
// lastAPIReqTS) and its totals are aggregated over several lines (requests),
// so the state carries both across calls and only the appended bytes need to
// be read. Parsing the same bytes in any number of calls yields the same
// aggregates as parsing them in one.
type claudeState struct {
	pos          tailPos
	uuidTS       map[string]int64
	lastAPIReqTS int64
	requests     map[string]*claudeAgg
	nextSeq      int
	touched      []*claudeAgg
}

func newClaudeState() *claudeState {
	return &claudeState{uuidTS: map[string]int64{}, requests: map[string]*claudeAgg{}}
}

// entries is the number of retained map entries, used to bound memory.
func (s *claudeState) entries() int { return len(s.uuidTS) + len(s.requests) }

// advance parses the complete lines appended since the previous call and
// returns the samples of the requests those lines created or changed, each
// with its full aggregate and in order of first appearance. A fresh state
// returns every sample of the file. On error the state must be discarded.
func (s *claudeState) advance(path string, f *os.File) ([]requestSample, error) {
	s.touched = s.touched[:0]
	if err := s.pos.readLines(f, s.consume); err != nil {
		return nil, err
	}
	sort.Slice(s.touched, func(i, j int) bool { return s.touched[i].seq < s.touched[j].seq })
	out := make([]requestSample, 0, len(s.touched))
	for _, cur := range s.touched {
		cur.touched = false
		if rs, ok := cur.sample(path); ok {
			out = append(out, rs)
		}
	}
	s.touched = s.touched[:0]
	return out, nil
}

func (s *claudeState) consume(line []byte) {
	var rec claudeLine
	if json.Unmarshal(line, &rec) != nil {
		return
	}
	tsMs := rec.Timestamp.UnixMilli()
	if rec.Timestamp.IsZero() {
		tsMs = 0
	}
	if rec.UUID != "" && tsMs > 0 {
		s.uuidTS[rec.UUID] = tsMs
	}
	switch rec.Type {
	case "api-request":
		if tsMs > 0 {
			s.lastAPIReqTS = tsMs
		}
	case "assistant":
		if rec.Message == nil || rec.Message.Usage == nil || rec.Message.Model == "" {
			return
		}
		u := rec.Message.Usage
		id := rec.RequestID
		if id == "" {
			id = rec.Message.ID
		}
		if id == "" {
			return
		}
		dedupKey := "claude:" + id
		cur := s.requests[dedupKey]
		if cur == nil {
			tReq := int64(0)
			if rec.ParentUUID != "" {
				tReq = s.uuidTS[rec.ParentUUID]
			}
			if s.lastAPIReqTS > 0 && (tReq == 0 || (s.lastAPIReqTS >= tReq && (tsMs == 0 || s.lastAPIReqTS <= tsMs))) {
				tReq = s.lastAPIReqTS
			}
			s.lastAPIReqTS = 0
			cur = &claudeAgg{
				key:          dedupKey,
				model:        rec.Message.Model,
				seq:          s.nextSeq,
				tReq:         tReq,
				firstThinkMs: -1,
			}
			s.nextSeq++
			s.requests[dedupKey] = cur
		}
		if !cur.touched {
			cur.touched = true
			s.touched = append(s.touched, cur)
		}
		cur.uncached = max(cur.uncached, nonNegU64(u.Input))
		cur.cacheRead = max(cur.cacheRead, nonNegU64(u.CacheRead))
		cur.cacheWrt = max(cur.cacheWrt, nonNegU64(u.CacheCreation))
		cur.output = max(cur.output, nonNegU64(u.Output))
		if u.OutputDetails != nil {
			// Verified on Claude Code transcripts: output_tokens already includes thinking_tokens.
			th := nonNegU64(u.OutputDetails.ThinkingTokens)
			if th > cur.output {
				th = cur.output
			}
			cur.reasoning = max(cur.reasoning, th)
		}
		if tsMs > 0 {
			if cur.tFirst == 0 || tsMs < cur.tFirst {
				cur.tFirst = tsMs
				cur.firstThinkMs = -1
				if d := rec.ThinkingDurationMs; d != nil && *d >= 0 && hasContentType(rec.Message.Content, "thinking") {
					cur.firstThinkMs = *d
				}
			}
			if tsMs > cur.tEnd {
				cur.tEnd = tsMs
			}
		}
	}
}

func (cur *claudeAgg) sample(path string) (requestSample, bool) {
	if cur.tEnd <= 0 || strings.HasPrefix(cur.model, "<") {
		return requestSample{}, false
	}
	if cur.uncached == 0 && cur.cacheRead == 0 && cur.cacheWrt == 0 && cur.output == 0 {
		return requestSample{}, false
	}
	rs := requestSample{
		dedupKey:            cur.key,
		sourcePath:          path,
		agent:               pb.Agent_AGENT_CLAUDE,
		model:               cur.model,
		tsMs:                cur.tEnd,
		uncachedInput:       cur.uncached,
		cacheRead:           cur.cacheRead,
		cacheWrite:          cur.cacheWrt,
		output:              cur.output,
		reasoningOutput:     min(cur.reasoning, cur.output),
		cacheWriteSupported: true,
	}
	// Claude Code writes one line per content block when the block completes,
	// so the earliest line marks the end of the first block, not its first
	// token. Only a leading thinking block carries its own duration, which
	// recovers the first-token time; other requests count toward usage only.
	// A thinking block delivered in one burst reports a near-zero duration
	// (real thinking runs well under 1 tok/ms), which would leave its
	// generation inside TTFT and inflate tok/s, so it is skipped too.
	if cur.firstThinkMs > 0 && cur.reasoning <= uint64(cur.firstThinkMs) && cur.output >= 16 && cur.tReq > 0 {
		tTok := cur.tFirst - cur.firstThinkMs
		genMs := cur.tEnd - tTok
		if tTok >= cur.tReq && genMs >= 200 {
			rs.speedValid = true
			rs.generationMs = genMs
			rs.speedTokPerSec = float64(cur.output) * 1000.0 / float64(genMs)
			rs.ttftMs = float64(tTok - cur.tReq)
		}
	}
	return rs, true
}

func hasContentType(content []struct {
	Type string `json:"type"`
}, typ string) bool {
	for _, c := range content {
		if c.Type == typ {
			return true
		}
	}
	return false
}

func nonNegU64(v int64) uint64 {
	if v <= 0 {
		return 0
	}
	return uint64(v)
}
