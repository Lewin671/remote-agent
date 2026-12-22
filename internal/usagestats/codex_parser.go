package usagestats

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

type codexUsageNumbers struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

type codexLine struct {
	Timestamp time.Time       `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// codexState is the resumable state of parsing one Codex rollout. Every
// sample is emitted exactly once, when its line is read, and later lines only
// depend on the turn timestamps, the model and the dedup sets kept here, so a
// resumed parse yields the same samples as a single pass over the whole file.
type codexState struct {
	pos             tailPos
	curModel        string
	tReq, tFirst    int64
	seenResponses   map[string]struct{}
	seenTotalTokens map[int64]struct{}
	prevCumTotal    int64
	lineIdx         int64
}

func newCodexState() *codexState {
	return &codexState{
		seenResponses:   map[string]struct{}{},
		seenTotalTokens: map[int64]struct{}{},
		prevCumTotal:    -1,
	}
}

// entries is the number of retained map entries, used to bound memory.
func (s *codexState) entries() int { return len(s.seenResponses) + len(s.seenTotalTokens) }

// advance parses the complete lines appended since the previous call and
// returns the samples they produced. On error the state must be discarded.
func (s *codexState) advance(path string, f *os.File) ([]requestSample, error) {
	var out []requestSample
	err := s.pos.readLines(f, func(line []byte) {
		out = s.consume(path, line, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *codexState) resetTurn(tsMs int64) {
	if tsMs > 0 {
		s.tReq = tsMs
	}
	s.tFirst = 0
}

func (s *codexState) noteFirst(tsMs int64) {
	if tsMs > 0 && s.tReq > 0 && s.tFirst == 0 && tsMs >= s.tReq {
		s.tFirst = tsMs
	}
}

func (s *codexState) consume(path string, line []byte, out []requestSample) []requestSample {
	s.lineIdx++
	var rec codexLine
	if json.Unmarshal(line, &rec) != nil {
		return out
	}
	tsMs := int64(0)
	if !rec.Timestamp.IsZero() {
		tsMs = rec.Timestamp.UnixMilli()
	}
	switch rec.Type {
	case "turn_context":
		var pl struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(rec.Payload, &pl) == nil && pl.Model != "" {
			s.curModel = pl.Model
		}
		if s.tReq == 0 && tsMs > 0 {
			s.tReq = tsMs
		}

	case "response_item":
		var pl struct {
			Type string `json:"type"`
			Role string `json:"role"`
		}
		if json.Unmarshal(rec.Payload, &pl) == nil {
			switch {
			case pl.Type == "custom_tool_call_output" || pl.Type == "function_call_output" || (pl.Type == "message" && pl.Role == "user"):
				s.resetTurn(tsMs)
			case pl.Type == "reasoning" || pl.Type == "custom_tool_call" || pl.Type == "function_call" || (pl.Type == "message" && pl.Role == "assistant"):
				s.noteFirst(tsMs)
			}
		}

	case "token_usage_record":
		var pl struct {
			ResponseID       string             `json:"response_id"`
			Usage            *codexUsageNumbers `json:"usage"`
			ThreadTokenUsage *codexUsageNumbers `json:"thread_token_usage"`
		}
		if json.Unmarshal(rec.Payload, &pl) == nil && pl.Usage != nil && s.curModel != "" {
			dedupKey := ""
			if pl.ResponseID != "" {
				dedupKey = "codex:" + pl.ResponseID
			} else {
				dedupKey = fmt.Sprintf("codex:%s:%d", path, s.lineIdx)
			}
			if _, seen := s.seenResponses[dedupKey]; !seen {
				s.seenResponses[dedupKey] = struct{}{}
				if pl.ThreadTokenUsage != nil && pl.ThreadTokenUsage.TotalTokens > 0 {
					s.seenTotalTokens[pl.ThreadTokenUsage.TotalTokens] = struct{}{}
					s.prevCumTotal = pl.ThreadTokenUsage.TotalTokens
				}
				if smp, ok := buildCodexSample(dedupKey, path, s.curModel, tsMs, s.tReq, s.tFirst, *pl.Usage); ok {
					out = append(out, smp)
				}
				// Next call starts from completion of tool output or next prompt; avoid reusing stale tFirst.
				s.tFirst = 0
			}
		}

	case "event_msg":
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(rec.Payload, &head) != nil {
			break
		}
		switch head.Type {
		case "task_started", "turn_started", "user_message":
			s.resetTurn(tsMs)
		case "agent_message", "agent_reasoning", "item_completed":
			s.noteFirst(tsMs)
		case "token_count":
			var tc struct {
				Info *struct {
					Total *codexUsageNumbers `json:"total_token_usage"`
					Last  *codexUsageNumbers `json:"last_token_usage"`
				} `json:"info"`
			}
			if json.Unmarshal(rec.Payload, &tc) == nil && tc.Info != nil && tc.Info.Last != nil && s.curModel != "" {
				cumTotal := int64(0)
				if tc.Info.Total != nil {
					cumTotal = tc.Info.Total.TotalTokens
				}
				if cumTotal > 0 {
					_, seen := s.seenTotalTokens[cumTotal]
					if seen || cumTotal == s.prevCumTotal {
						break
					}
					s.seenTotalTokens[cumTotal] = struct{}{}
					s.prevCumTotal = cumTotal
				} else {
					// Without monotonic total_token_usage, skip duplicate identical last snapshot at same timestamp.
					s.prevCumTotal = cumTotal
				}
				dedupKey := fmt.Sprintf("codex-tc:%s:%d", path, s.lineIdx)
				if cumTotal > 0 {
					dedupKey = fmt.Sprintf("codex-tot:%s:%d", path, cumTotal)
				}
				if smp, ok := buildCodexSample(dedupKey, path, s.curModel, tsMs, s.tReq, s.tFirst, *tc.Info.Last); ok {
					out = append(out, smp)
				}
				s.tFirst = 0
			}
		}
	}
	return out
}

func buildCodexSample(dedupKey, sourcePath, model string, tsMs, tReq, tFirst int64, u codexUsageNumbers) (requestSample, bool) {
	if tsMs <= 0 || strings.TrimSpace(model) == "" {
		return requestSample{}, false
	}
	// Verified against Codex rollouts: input_tokens == uncached + cached_input_tokens + cache_write_input_tokens,
	// output_tokens includes reasoning_output_tokens, and rare {in:0, out:0, total:>0} snapshots should be skipped.
	if u.InputTokens <= 0 && u.OutputTokens <= 0 {
		return requestSample{}, false
	}
	inTotal := nonNegU64(u.InputTokens)
	cacheRead := min(inTotal, nonNegU64(u.CachedInputTokens))
	remAfterRead := inTotal - cacheRead
	cacheWrite := min(remAfterRead, nonNegU64(u.CacheWriteInputTokens))
	uncached := remAfterRead - cacheWrite

	output := nonNegU64(u.OutputTokens)
	reasoning := min(output, nonNegU64(u.ReasoningOutputTokens))
	cwSupported := u.CacheWriteInputTokens > 0

	rs := requestSample{
		dedupKey:            dedupKey,
		sourcePath:          sourcePath,
		agent:               pb.Agent_AGENT_CODEX,
		model:               model,
		tsMs:                tsMs,
		uncachedInput:       uncached,
		cacheRead:           cacheRead,
		cacheWrite:          cacheWrite,
		output:              output,
		reasoningOutput:     reasoning,
		cacheWriteSupported: cwSupported,
	}
	if output >= 16 && tReq > 0 && tFirst > 0 && tsMs > tFirst && tReq <= tFirst {
		genMs := tsMs - tFirst
		if genMs >= 200 {
			rs.speedValid = true
			rs.generationMs = genMs
			rs.speedTokPerSec = float64(output) * 1000.0 / float64(genMs)
			rs.ttftMs = float64(tFirst - tReq)
		}
	}
	return rs, true
}
