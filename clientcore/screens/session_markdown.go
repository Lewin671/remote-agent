package screens

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/markdown"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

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
			}
		case *corev1.SessionTimelineItem_QuietScheduledGroup:
			if g := k.QuietScheduledGroup; g != nil && g.Expanded {
				populateTimelineMarkdown(st, g.Items)
			}
		}
	}
}
