package screens

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

func foldQuietScheduledItemsWithSpans(
	items []*corev1.SessionTimelineItem,
	spans []schedule.QuietSpan,
	cal lists.Calendar,
	win *corev1.SessionWindowRequest,
) []*corev1.SessionTimelineItem {
	if len(spans) < 2 {
		return items
	}
	spanByFrom := make(map[uint64]schedule.QuietSpan, len(spans))
	for _, sp := range spans {
		spanByFrom[sp.FromSeq] = sp
	}

	expandedIDs := make(map[string]bool)
	var revealSeq uint64
	var revealRunID string
	if win != nil {
		revealSeq = win.RevealSeq
		revealRunID = win.RevealRunId
		for _, id := range win.ExpandedGroupIds {
			expandedIDs[id] = true
		}
	}

	out := make([]*corev1.SessionTimelineItem, 0, len(items))
	for at := 0; at < len(items); {
		it := items[at]
		sp, ok := spanByFrom[it.Seq]
		if !ok || it.Seq == 0 {
			out = append(out, it)
			at++
			continue
		}
		var covered []*corev1.SessionTimelineItem
		var times []int64
		var runIDs []string
		cur := sp
		next := at
		for {
			times = append(times, cur.TimeMs)
			runIDs = append(runIDs, cur.RunID)
			for next < len(items) && items[next].Seq <= cur.EndSeq {
				covered = append(covered, items[next])
				next++
			}
			if next >= len(items) {
				break
			}
			following, hasNext := spanByFrom[items[next].Seq]
			if !hasNext || following.TaskID != sp.TaskID || !cal.SameLocalDay(sp.TimeMs, following.TimeMs) {
				break
			}
			cur = following
		}
		if len(times) > 1 {
			groupID := "quiet-" + sp.RunID
			expanded := expandedIDs[groupID] ||
				(revealSeq > 0 && revealSeq >= sp.FromSeq && revealSeq <= cur.EndSeq) ||
				(revealRunID != "" && slices.Contains(runIDs, revealRunID))
			timeParts := make([]*corev1.Text, 0, len(times))
			for _, tms := range times {
				timeParts = append(timeParts, text.Time(tms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
			}
			title := text.Msg(text.KeySessionQuietChecks, text.ArgText("times", text.Join(text.KeyCommonListSeparator, timeParts...)))
			out = append(out, &corev1.SessionTimelineItem{
				Id:     groupID,
				Seq:    sp.FromSeq,
				EndSeq: cur.EndSeq,
				Kind: &corev1.SessionTimelineItem_QuietScheduledGroup{
					QuietScheduledGroup: &corev1.SessionQuietScheduledGroupItem{
						GroupId:         groupID,
						ScheduledTaskId: sp.TaskID,
						RunCount:        int32(len(times)),
						RunIds:          runIDs,
						Title:           title,
						Expanded:        expanded,
						Items:           covered,
					},
				},
			})
		} else {
			out = append(out, covered...)
		}
		if next > at {
			at = next
		} else {
			at++
		}
	}
	return out
}

func applyTimelineWindow(out *corev1.SessionTimelineView, all []*corev1.SessionTimelineItem, win *corev1.SessionWindowRequest, ui *SessionUIState, eventRev uint64) bool {
	out.TotalItems = int32(len(all))
	managed := win == nil || win.Limit <= 0
	record := func(hasLocal bool) bool {
		if managed && ui != nil {
			ui.ManagedValid, ui.ManagedEventRev = true, eventRev
			ui.ManagedTotalItems, ui.ManagedFirstSeq, ui.ManagedHasLocalEarlier = out.TotalItems, out.WindowFirstSeq, hasLocal
		}
		return hasLocal
	}
	if len(all) == 0 {
		return record(false)
	}

	limit := DefaultSessionWindowLimit
	var beforeSeq, aroundSeq, revealSeq uint64
	var revealRunID string
	if win != nil {
		if win.Limit > 0 {
			limit = int(win.Limit)
		}
		beforeSeq = win.BeforeSeq
		aroundSeq = win.AroundSeq
		revealSeq = win.RevealSeq
		revealRunID = win.RevealRunId
	}
	if managed && ui != nil && ui.WindowLimit > 0 {
		limit = int(ui.WindowLimit)
	}

	anchorIdx := -1
	if revealRunID != "" {
		for i, it := range all {
			if q := it.GetQuietScheduledGroup(); q != nil && slices.Contains(q.RunIds, revealRunID) {
				anchorIdx = i
				out.AnchorItemId = it.Id
				break
			}
			if um := it.GetUserMessage(); um != nil && um.ScheduledRunId == revealRunID {
				anchorIdx = i
				out.AnchorItemId = it.Id
				break
			}
			if nr := it.GetNotifyReceipt(); nr != nil && nr.ScheduledRunId == revealRunID {
				anchorIdx = i
				out.AnchorItemId = it.Id
				break
			}
		}
	}
	if anchorIdx < 0 {
		targetSeq := revealSeq
		if targetSeq == 0 {
			targetSeq = aroundSeq
		}
		if targetSeq > 0 {
			for i, it := range all {
				if it.Seq == targetSeq || (it.EndSeq >= targetSeq && it.Seq <= targetSeq) {
					anchorIdx = i
					out.AnchorItemId = it.Id
					break
				}
			}
		}
	}

	end := len(all)
	if beforeSeq > 0 {
		for end > 0 && all[end-1].Seq >= beforeSeq {
			end--
		}
	} else if anchorIdx >= 0 {
		half := limit / 2
		start := anchorIdx - half
		if start < 0 {
			start = 0
		}
		end = start + limit
		if end > len(all) {
			end = len(all)
			start = end - limit
			if start < 0 {
				start = 0
			}
		}
		return record(sliceWindow(out, all, start, end))
	}

	start := end - limit
	if start < 0 {
		start = 0
	}
	return record(sliceWindow(out, all, start, end))
}

func sliceWindow(out *corev1.SessionTimelineView, all []*corev1.SessionTimelineItem, start, end int) bool {
	if start > end {
		start = end
	}
	window := slices.Clone(all[start:end])
	out.Items = window
	if len(window) > 0 {
		out.WindowFirstSeq = window[0].Seq
		last := window[len(window)-1]
		if last.EndSeq > last.Seq {
			out.WindowLastSeq = last.EndSeq
		} else {
			out.WindowLastSeq = last.Seq
		}
	}
	return start > 0
}
