package screens

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/markdown"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

const androidCollapsedPlanLines = 14

func parseScreenMarkdown(st *State, md string) *corev1.MarkdownDocument {
	if md == "" {
		return nil
	}
	if st != nil {
		ss := ensureScheduleState(st)
		if ss.Markdown == nil {
			ss.Markdown = markdown.NewCache()
		}
		return ss.Markdown.Parse(md)
	}
	return markdown.Parse(md)
}

func firstLinesIfLonger(s string, maxLines int) (string, bool) {
	if maxLines <= 0 || s == "" {
		return "", false
	}
	lines := 1
	cutAt := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\r' && c != '\n' {
			continue
		}
		if lines == maxLines && cutAt < 0 {
			cutAt = i
		}
		lines++
		if c == '\r' && i+1 < len(s) && s[i+1] == '\n' {
			i++
		}
		if lines > maxLines && cutAt >= 0 {
			// Normalize CRLF/CR in the prefix to '\n' like Kotlin lines().take(maxLines).joinToString("\n").
			prefix := strings.ReplaceAll(s[:cutAt], "\r\n", "\n")
			prefix = strings.ReplaceAll(prefix, "\r", "\n")
			return prefix, true
		}
	}
	return "", false
}

func populateTimelineMarkdown(st *State, items []*corev1.SessionTimelineItem) {
	for _, it := range items {
		if it == nil {
			continue
		}
		switch k := it.Kind.(type) {
		case *corev1.SessionTimelineItem_AgentMessage:
			if a := k.AgentMessage; a != nil && a.Markdown != "" && a.Document == nil {
				a.Document = parseScreenMarkdown(st, a.Markdown)
			}
		case *corev1.SessionTimelineItem_Reasoning:
			if r := k.Reasoning; r != nil && r.Markdown != "" && r.Document == nil {
				r.Document = parseScreenMarkdown(st, r.Markdown)
			}
		case *corev1.SessionTimelineItem_AsyncQuestion:
			if aq := k.AsyncQuestion; aq != nil {
				for _, q := range aq.Questions {
					if q != nil && q.QuestionText != "" && q.QuestionDocument == nil {
						q.QuestionDocument = parseScreenMarkdown(st, q.QuestionText)
					}
				}
			}
		case *corev1.SessionTimelineItem_Plan:
			if p := k.Plan; p != nil && p.Markdown != "" && p.Document == nil {
				p.Document = parseScreenMarkdown(st, p.Markdown)
				if prefix, folded := firstLinesIfLonger(p.Markdown, androidCollapsedPlanLines); folded {
					p.FoldedDocument = parseScreenMarkdown(st, prefix)
				}
			}
		case *corev1.SessionTimelineItem_QuietScheduledGroup:
			if g := k.QuietScheduledGroup; g != nil {
				populateTimelineMarkdown(st, g.Items)
			}
		}
	}
}
