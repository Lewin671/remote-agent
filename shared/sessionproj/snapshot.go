package sessionproj

import (
	"cmp"
	"slices"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

// ExportSnapshot serializes the complete canonical Reducer fold state at throughSeq
// so FromSnapshot(agent, snap) + Append((throughSeq+1..N]) reproduces Reduce(1..N).
func (r *Reducer) ExportSnapshot(throughSeq uint64) *v1.SessionHistorySnapshot {
	snap := &v1.SessionHistorySnapshot{
		ThroughSeq:            throughSeq,
		UnfinishedSeqs:        sortedSeqs(r.unfinished),
		NoResultSeqs:          sortedSeqs(r.noResult),
		ActivePlan:            proto.CloneOf(r.plan),
		ActivePlanSeq:         r.activePlanSeq,
		ActivePlanMarkdown:    r.activePlanMarkdown,
		Running:               r.running,
		RunningSeq:            r.runningSeq,
		ScheduledClosed:       r.scheduledClosed,
		IdleClosed:            r.idleClosed,
		ModeKnown:             r.mode.known,
		ModeRaw:               r.mode.raw,
		Model:                 r.model,
		HasExpected:           r.hasExpected,
		ExpectedModel:         r.expectedModel,
		ExpectedEffort:        r.expectedEffort,
		Planned:               r.planned,
		LatestUsage:           proto.CloneOf(r.usage),
		PrevInputTokens:       r.prevInputTokens,
		PrevOutputTokens:      r.prevOutputTokens,
		HasTurnTokenBase:      r.hasTurnTokenBase,
		TurnStartInputTokens:  r.turnStartInputTokens,
		TurnStartOutputTokens: r.turnStartOutputTokens,
		HasCompacting:         r.hasCompacting,
		CompactingSeq:         r.compactingSeq,
		Submitted:             int32(r.submitted),
		HasUnclaimed:          r.hasUnclaimed,
		UnclaimedSeq:          r.unclaimedSeq,
		TypedLocallySeqs:      sortedSeqs(r.typedLocally),
		SeenUserMessage:       r.seenUserMessage,
	}

	if len(r.tools) > 0 {
		snap.RunningTools = make([]*v1.SnapshotRunningTool, len(r.tools))
		for i, t := range r.tools {
			snap.RunningTools[i] = runningToolToProto(t)
		}
	}

	if len(r.unfinishedByID) > 0 {
		ids := make([]string, 0, len(r.unfinishedByID))
		for id := range r.unfinishedByID {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		snap.UnfinishedById = make([]*v1.SnapshotRunningTool, len(ids))
		for i, id := range ids {
			snap.UnfinishedById[i] = runningToolToProto(r.unfinishedByID[id])
		}
	}

	if len(r.background) > 0 {
		snap.BackgroundTools = make([]*v1.SnapshotBackgroundTool, len(r.background))
		for i, b := range r.background {
			snap.BackgroundTools[i] = &v1.SnapshotBackgroundTool{
				Tool:         runningToolToProto(b.Tool),
				Returned:     b.Returned,
				Background:   b.Background,
				BackgroundId: b.BackgroundId,
			}
		}
	}

	if len(r.completedAt) > 0 {
		snap.CompletedAt = make(map[uint64]uint64, len(r.completedAt))
		for k, v := range r.completedAt {
			snap.CompletedAt[k] = v
		}
	}

	if len(r.approvals.keys) > 0 {
		snap.PendingApprovals = make([]*v1.SnapshotPendingApproval, len(r.approvals.keys))
		for i, id := range r.approvals.keys {
			snap.PendingApprovals[i] = &v1.SnapshotPendingApproval{
				ApprovalId: id,
				Request:    proto.CloneOf(r.approvals.vals[i]),
				Seq:        r.approvalSeqs[id],
			}
		}
	}

	if len(r.resolved) > 0 {
		snap.ResolvedApprovals = make(map[string]*v1.SnapshotResolvedApproval, len(r.resolved))
		for id, ra := range r.resolved {
			snap.ResolvedApprovals[id] = &v1.SnapshotResolvedApproval{
				Decision: ra.Decision,
				Message:  ra.Message,
				Origin:   proto.CloneOf(ra.Origin),
			}
		}
	}

	if len(r.approvalReqsByDigest) > 0 {
		keys := make([]digestKey, 0, len(r.approvalReqsByDigest))
		for dk := range r.approvalReqsByDigest {
			keys = append(keys, dk)
		}
		slices.SortFunc(keys, compareDigestKeys)
		snap.ApprovalReqsByDigest = make([]*v1.SnapshotApprovalDigestEntry, 0, len(keys))
		for _, dk := range keys {
			rs := r.approvalReqsByDigest[dk]
			if len(rs) == 0 {
				continue
			}
			// len >= 2 is permanently ambiguous for unambiguous digest matching.
			limit := len(rs)
			if limit > 2 {
				limit = 2
			}
			recs := make([]*v1.SnapshotApprovalReqRecord, limit)
			for i := 0; i < limit; i++ {
				recs[i] = &v1.SnapshotApprovalReqRecord{Id: rs[i].id, Seq: rs[i].seq}
			}
			snap.ApprovalReqsByDigest = append(snap.ApprovalReqsByDigest, &v1.SnapshotApprovalDigestEntry{
				Name:    dk.name,
				Digest:  dk.digest,
				Records: recs,
			})
		}
	}

	if len(r.toolCallsByDigest) > 0 {
		keys := make([]digestKey, 0, len(r.toolCallsByDigest))
		for dk := range r.toolCallsByDigest {
			keys = append(keys, dk)
		}
		slices.SortFunc(keys, compareDigestKeys)
		snap.ToolCallsByDigest = make([]*v1.SnapshotToolDigestEntry, 0, len(keys))
		for _, dk := range keys {
			cs := r.toolCallsByDigest[dk]
			if len(cs) == 0 {
				continue
			}
			limit := len(cs)
			if limit > 2 {
				limit = 2
			}
			snap.ToolCallsByDigest = append(snap.ToolCallsByDigest, &v1.SnapshotToolDigestEntry{
				Name:   dk.name,
				Digest: dk.digest,
				Seqs:   slices.Clone(cs[:limit]),
			})
		}
	}

	if len(r.questions.keys) > 0 {
		snap.PendingQuestions = make([]*v1.SnapshotPendingQuestion, len(r.questions.keys))
		for i, id := range r.questions.keys {
			snap.PendingQuestions[i] = &v1.SnapshotPendingQuestion{
				QuestionId: id,
				Request:    proto.CloneOf(r.questions.vals[i]),
				Seq:        r.questionSeqs[id],
				AskedAtMs:  r.questionTimes[id],
			}
		}
	}

	if len(r.answered) > 0 {
		snap.AnsweredQuestions = make(map[string]*v1.SnapshotAnsweredQuestion, len(r.answered))
		for id, aq := range r.answered {
			snap.AnsweredQuestions[id] = &v1.SnapshotAnsweredQuestion{
				Answers: slices.Clone(aq.Answers),
				Origin:  proto.CloneOf(aq.Origin),
			}
		}
	}

	if len(r.plansBySeq) > 0 {
		snap.PlansBySeq = make(map[uint64]string, len(r.plansBySeq))
		for seq, txt := range r.plansBySeq {
			snap.PlansBySeq[seq] = txt
		}
	}

	if len(r.turnTokens) > 0 {
		snap.TurnTokens = make(map[uint64]int64, len(r.turnTokens))
		for seq, tok := range r.turnTokens {
			snap.TurnTokens[seq] = tok
		}
	}

	if len(r.compactions) > 0 {
		seqs := make([]uint64, 0, len(r.compactions))
		for seq := range r.compactions {
			seqs = append(seqs, seq)
		}
		slices.Sort(seqs)
		snap.Compactions = make([]*v1.SnapshotCompaction, len(seqs))
		for i, seq := range seqs {
			c := r.compactions[seq]
			sc := &v1.SnapshotCompaction{Seq: seq}
			if c.before != nil {
				v := *c.before
				sc.BeforePercent = &v
			}
			if c.after != nil {
				v := *c.after
				sc.AfterPercent = &v
			}
			snap.Compactions[i] = sc
		}
	}

	if len(r.queuedAt) > 0 {
		snap.QueuedAt = make(map[string]uint64, len(r.queuedAt))
		for id, seq := range r.queuedAt {
			snap.QueuedAt[id] = seq
		}
	}

	if len(r.inputs.keys) > 0 {
		snap.Inputs = make([]*v1.SnapshotInputRecord, len(r.inputs.keys))
		for i, id := range r.inputs.keys {
			rec := &v1.SnapshotInputRecord{
				RequestId: id,
				Status:    r.inputs.vals[i],
				LastSeq:   r.inputSeqs[id],
				Detail:    proto.CloneOf(r.inputDetails[id]),
				Accepted:  acceptedInputToProto(r.accepted[id]),
			}
			if reason, ok := r.failures[id]; ok {
				cp := reason
				rec.FailureReason = &cp
			}
			snap.Inputs[i] = rec
		}
	}

	if len(r.unsent.keys) > 0 {
		snap.Unsent = make([]*v1.SnapshotUnsentInput, len(r.unsent.keys))
		for i, id := range r.unsent.keys {
			snap.Unsent[i] = &v1.SnapshotUnsentInput{
				RequestId: id,
				Seq:       r.unsent.vals[i],
			}
		}
	}

	if len(r.terminalChanges) > 0 {
		seqs := make([]uint64, 0, len(r.terminalChanges))
		for seq := range r.terminalChanges {
			seqs = append(seqs, seq)
		}
		slices.Sort(seqs)
		snap.TerminalChanges = make([]*v1.SnapshotTerminalChangeEntry, len(seqs))
		for i, seq := range seqs {
			cs := r.terminalChanges[seq]
			outCs := make([]*v1.SnapshotTerminalChange, 0, len(cs))
			for _, ch := range cs {
				if m := ch.GetMode(); m != nil {
					outCs = append(outCs, &v1.SnapshotTerminalChange{
						Kind: &v1.SnapshotTerminalChange_Mode{
							Mode: &v1.SnapshotTerminalModeChange{
								Mode:    m.Mode,
								RawMode: m.RawMode,
							},
						},
					})
				} else if m := ch.GetModel(); m != nil {
					outCs = append(outCs, &v1.SnapshotTerminalChange{
						Kind: &v1.SnapshotTerminalChange_Model{
							Model: &v1.SnapshotTerminalModelChange{
								Model:  m.Model,
								Effort: m.Effort,
							},
						},
					})
				}
			}
			snap.TerminalChanges[i] = &v1.SnapshotTerminalChangeEntry{
				Seq:     seq,
				Changes: outCs,
			}
		}
	}

	if len(r.forkSourceTitles) > 0 {
		snap.ForkedSourceTitles = make(map[string]string, len(r.forkSourceTitles))
		for sid, title := range r.forkSourceTitles {
			snap.ForkedSourceTitles[sid] = title
		}
	}

	return snap
}

// FromSnapshot constructs a Reducer seeded from snap for agent.
func FromSnapshot(agent v1.Agent, snap *v1.SessionHistorySnapshot) *Reducer {
	r := NewReducer(agent)
	r.LoadSnapshot(agent, snap)
	return r
}

// LoadSnapshot resets r and populates its canonical state from snap.
func (r *Reducer) LoadSnapshot(agent v1.Agent, snap *v1.SessionHistorySnapshot) {
	r.Reset(agent)
	if snap == nil {
		return
	}

	for _, t := range snap.RunningTools {
		if rt := runningToolFromProto(t); rt != nil {
			r.tools = append(r.tools, rt)
		}
	}
	if len(snap.UnfinishedById) > 0 {
		r.unfinishedByID = make(map[string]*RunningTool, len(snap.UnfinishedById))
		for _, t := range snap.UnfinishedById {
			if rt := runningToolFromProto(t); rt != nil && rt.CallId != "" {
				r.unfinishedByID[rt.CallId] = rt
			}
		}
	}
	for _, b := range snap.BackgroundTools {
		if b == nil {
			continue
		}
		r.background = append(r.background, &BackgroundTool{
			Tool:         runningToolFromProto(b.Tool),
			Returned:     b.Returned,
			Background:   b.Background,
			BackgroundId: b.BackgroundId,
		})
	}
	if len(snap.CompletedAt) > 0 {
		r.completedAt = make(map[uint64]uint64, len(snap.CompletedAt))
		for k, v := range snap.CompletedAt {
			r.completedAt[k] = v
		}
	}
	if len(snap.UnfinishedSeqs) > 0 {
		r.unfinished = make(map[uint64]struct{}, len(snap.UnfinishedSeqs))
		for _, seq := range snap.UnfinishedSeqs {
			r.unfinished[seq] = struct{}{}
		}
	}
	if len(snap.NoResultSeqs) > 0 {
		r.noResult = make(map[uint64]struct{}, len(snap.NoResultSeqs))
		for _, seq := range snap.NoResultSeqs {
			r.noResult[seq] = struct{}{}
		}
	}

	if len(snap.PendingApprovals) > 0 {
		r.approvalSeqs = make(map[string]uint64, len(snap.PendingApprovals))
		for _, pa := range snap.PendingApprovals {
			if pa == nil || pa.ApprovalId == "" {
				continue
			}
			r.approvals.set(pa.ApprovalId, proto.CloneOf(pa.Request))
			r.approvalSeqs[pa.ApprovalId] = pa.Seq
		}
	}
	if len(snap.ResolvedApprovals) > 0 {
		r.resolved = make(map[string]*ResolvedApproval, len(snap.ResolvedApprovals))
		for id, ra := range snap.ResolvedApprovals {
			if ra == nil {
				continue
			}
			r.resolved[id] = &ResolvedApproval{
				Decision: ra.Decision,
				Message:  ra.Message,
				Origin:   proto.CloneOf(ra.Origin),
			}
		}
	}
	for _, entry := range snap.ApprovalReqsByDigest {
		if entry == nil || len(entry.Records) == 0 {
			continue
		}
		dk := digestKey{entry.Name, entry.Digest}
		recs := make([]approvalReqRecord, 0, len(entry.Records))
		for _, rec := range entry.Records {
			if rec != nil {
				recs = append(recs, approvalReqRecord{id: rec.Id, seq: rec.Seq})
			}
		}
		if len(recs) > 0 {
			putMap(&r.approvalReqsByDigest, dk, recs)
		}
	}
	if len(snap.ToolCallsByDigest) > 0 {
		r.toolCallsByDigest = make(map[digestKey][]uint64, len(snap.ToolCallsByDigest))
		for _, entry := range snap.ToolCallsByDigest {
			if entry == nil || len(entry.Seqs) == 0 {
				continue
			}
			dk := digestKey{entry.Name, entry.Digest}
			r.toolCallsByDigest[dk] = slices.Clone(entry.Seqs)
		}
	}

	if len(snap.PendingQuestions) > 0 {
		r.questionSeqs = make(map[string]uint64, len(snap.PendingQuestions))
		r.questionTimes = make(map[string]int64, len(snap.PendingQuestions))
		for _, pq := range snap.PendingQuestions {
			if pq == nil || pq.QuestionId == "" {
				continue
			}
			r.questions.set(pq.QuestionId, proto.CloneOf(pq.Request))
			r.questionSeqs[pq.QuestionId] = pq.Seq
			r.questionTimes[pq.QuestionId] = pq.AskedAtMs
		}
	}
	if len(snap.AnsweredQuestions) > 0 {
		r.answered = make(map[string]*AnsweredQuestion, len(snap.AnsweredQuestions))
		for id, aq := range snap.AnsweredQuestions {
			if aq == nil {
				continue
			}
			r.answered[id] = &AnsweredQuestion{
				Answers: slices.Clone(aq.Answers),
				Origin:  proto.CloneOf(aq.Origin),
			}
		}
	}

	r.plan = proto.CloneOf(snap.ActivePlan)
	r.activePlanSeq = snap.ActivePlanSeq
	r.activePlanMarkdown = snap.ActivePlanMarkdown
	if len(snap.PlansBySeq) > 0 {
		r.plansBySeq = make(map[uint64]string, len(snap.PlansBySeq))
		for seq, txt := range snap.PlansBySeq {
			r.plansBySeq[seq] = txt
		}
	}
	if r.activePlanSeq > 0 && r.activePlanMarkdown != "" {
		if _, ok := r.plansBySeq[r.activePlanSeq]; !ok {
			putMap(&r.plansBySeq, r.activePlanSeq, r.activePlanMarkdown)
		}
	}

	r.running = snap.Running
	r.runningSeq = snap.RunningSeq
	r.scheduledClosed = snap.ScheduledClosed
	r.idleClosed = snap.IdleClosed
	r.mode = modeValue{known: snap.ModeKnown, raw: snap.ModeRaw}
	r.model = snap.Model
	r.hasExpected = snap.HasExpected
	r.expectedModel = snap.ExpectedModel
	r.expectedEffort = snap.ExpectedEffort
	r.planned = snap.Planned

	r.usage = proto.CloneOf(snap.LatestUsage)
	r.prevInputTokens = snap.PrevInputTokens
	r.prevOutputTokens = snap.PrevOutputTokens
	r.hasTurnTokenBase = snap.HasTurnTokenBase
	r.turnStartInputTokens = snap.TurnStartInputTokens
	r.turnStartOutputTokens = snap.TurnStartOutputTokens
	if len(snap.TurnTokens) > 0 {
		r.turnTokens = make(map[uint64]int64, len(snap.TurnTokens))
		for seq, tok := range snap.TurnTokens {
			r.turnTokens[seq] = tok
		}
	}
	r.hasCompacting = snap.HasCompacting
	r.compactingSeq = snap.CompactingSeq
	if len(snap.Compactions) > 0 {
		r.compactions = make(map[uint64]compactionState, len(snap.Compactions))
		for _, sc := range snap.Compactions {
			if sc == nil {
				continue
			}
			var cs compactionState
			if sc.BeforePercent != nil {
				v := *sc.BeforePercent
				cs.before = &v
			}
			if sc.AfterPercent != nil {
				v := *sc.AfterPercent
				cs.after = &v
			}
			r.compactions[sc.Seq] = cs
		}
	}

	r.submitted = int(snap.Submitted)
	r.hasUnclaimed = snap.HasUnclaimed
	r.unclaimedSeq = snap.UnclaimedSeq
	if len(snap.TypedLocallySeqs) > 0 {
		r.typedLocally = make(map[uint64]struct{}, len(snap.TypedLocallySeqs))
		for _, seq := range snap.TypedLocallySeqs {
			r.typedLocally[seq] = struct{}{}
		}
	}
	if len(snap.QueuedAt) > 0 {
		r.queuedAt = make(map[string]uint64, len(snap.QueuedAt))
		for id, seq := range snap.QueuedAt {
			r.queuedAt[id] = seq
		}
	}
	if len(snap.Inputs) > 0 {
		r.inputSeqs = make(map[string]uint64, len(snap.Inputs))
		for _, rec := range snap.Inputs {
			if rec == nil || rec.RequestId == "" {
				continue
			}
			r.inputs.set(rec.RequestId, rec.Status)
			r.inputSeqs[rec.RequestId] = rec.LastSeq
			if rec.Detail != nil {
				putMap(&r.inputDetails, rec.RequestId, proto.CloneOf(rec.Detail))
			}
			if acc := acceptedInputFromProto(rec.Accepted); acc != nil {
				putMap(&r.accepted, rec.RequestId, acc)
			}
			if rec.FailureReason != nil {
				putMap(&r.failures, rec.RequestId, *rec.FailureReason)
			}
		}
	}
	for _, u := range snap.Unsent {
		if u != nil && u.RequestId != "" {
			r.unsent.set(u.RequestId, u.Seq)
		}
	}

	for _, entry := range snap.TerminalChanges {
		if entry == nil || len(entry.Changes) == 0 {
			continue
		}
		var cs []*TerminalChange
		for _, ch := range entry.Changes {
			if ch == nil {
				continue
			}
			if m := ch.GetMode(); m != nil {
				cs = append(cs, &TerminalChange{
					Kind: &TerminalChangeMode{
						Mode: &TerminalModeChange{
							Mode:    m.Mode,
							RawMode: m.RawMode,
						},
					},
				})
			} else if m := ch.GetModel(); m != nil {
				cs = append(cs, &TerminalChange{
					Kind: &TerminalChangeModel{
						Model: &TerminalModelChange{
							Model:  m.Model,
							Effort: m.Effort,
						},
					},
				})
			}
		}
		if len(cs) > 0 {
			putMap(&r.terminalChanges, entry.Seq, cs)
		}
	}

	if len(snap.ForkedSourceTitles) > 0 {
		r.forkSourceTitles = make(map[string]string, len(snap.ForkedSourceTitles))
		for sid, title := range snap.ForkedSourceTitles {
			r.forkSourceTitles[sid] = title
		}
	}
	r.seenUserMessage = snap.SeenUserMessage
}

func runningToolToProto(t *RunningTool) *v1.SnapshotRunningTool {
	if t == nil {
		return nil
	}
	return &v1.SnapshotRunningTool{
		Title:       t.Title,
		CallId:      t.CallId,
		SinceMs:     t.SinceMs,
		Kind:        t.Kind,
		ItemType:    t.ItemType,
		Seq:         t.Seq,
		Input:       t.Input,
		InputDigest: t.InputDigest,
	}
}

func runningToolFromProto(t *v1.SnapshotRunningTool) *RunningTool {
	if t == nil {
		return nil
	}
	return &RunningTool{
		Title:       t.Title,
		CallId:      t.CallId,
		SinceMs:     t.SinceMs,
		Kind:        t.Kind,
		ItemType:    t.ItemType,
		Seq:         t.Seq,
		Input:       t.Input,
		InputDigest: t.InputDigest,
	}
}

func acceptedInputToProto(a *AcceptedInput) *v1.SnapshotAcceptedInput {
	if a == nil {
		return nil
	}
	return &v1.SnapshotAcceptedInput{
		Text:     a.Text,
		ImageIds: slices.Clone(a.ImageIds),
		Origin:   proto.CloneOf(a.Origin),
		Stage:    a.Stage,
		Files:    cloneSentFiles(a.Files),
		TimeMs:   a.TimeMs,
	}
}

func acceptedInputFromProto(a *v1.SnapshotAcceptedInput) *AcceptedInput {
	if a == nil {
		return nil
	}
	return &AcceptedInput{
		Text:     a.Text,
		ImageIds: slices.Clone(a.ImageIds),
		Origin:   proto.CloneOf(a.Origin),
		Stage:    a.Stage,
		Files:    cloneSentFiles(a.Files),
		TimeMs:   a.TimeMs,
	}
}

func compareDigestKeys(a, b digestKey) int {
	if c := cmp.Compare(a.name, b.name); c != 0 {
		return c
	}
	return cmp.Compare(a.digest, b.digest)
}
