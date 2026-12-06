package quota

import (
	"math"
	"strconv"

	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

// BeijingOffsetMinutes is UTC+8 (no DST). All displayed quota times use Beijing time.
const BeijingOffsetMinutes int32 = 8 * 60

const (
	freshMinutesMax    int64 = 30
	warningUsedPercent int32 = 80
	msPerMinute        int64 = 60_000
	msPerHour          int64 = 3_600_000
	msPerDay           int64 = 86_400_000
	beijingOffsetMs    int64 = int64(BeijingOffsetMinutes) * msPerMinute
)

// Descriptor describes how a named quota window is labeled and grouped.
type Descriptor struct {
	Label      *corev1.Text
	GroupLabel *corev1.Text
	PoolName   *corev1.Text
}

var antigravityOrder = []string{
	"gemini-5h",
	"gemini-weekly",
	"gemini-argon-wtu-weekly",
	"3p-5h",
	"3p-weekly",
}

// KnownWindows returns the canonical window order for an agent.
func KnownWindows(agent v1.Agent) []string {
	if agent == v1.Agent_AGENT_ANTIGRAVITY {
		return antigravityOrder
	}
	return lists.AgentInfo(agent).QuotaWindows
}

// WindowDescriptor resolves user-facing label, optional group header, and pool label for a window.
func WindowDescriptor(agent v1.Agent, name string) Descriptor {
	if agent == v1.Agent_AGENT_ANTIGRAVITY {
		switch name {
		case "gemini-5h":
			return Descriptor{
				Label:      text.Msg(text.KeyQuotaNamedHours, text.Str("name", "Gemini"), text.Int("count", 5)),
				GroupLabel: text.Plain("Gemini"),
				PoolName:   text.Plain("Gemini"),
			}
		case "gemini-weekly":
			return Descriptor{
				Label:      text.Msg(text.KeyQuotaNamedDays, text.Str("name", "Gemini"), text.Int("count", 7)),
				GroupLabel: text.Plain("Gemini"),
				PoolName:   text.Plain("Gemini"),
			}
		case "gemini-argon-wtu-weekly":
			return Descriptor{
				Label:      text.Msg(text.KeyQuotaNamedDays, text.Str("name", "Gemini 4 Argon"), text.Int("count", 7)),
				GroupLabel: text.Plain("Gemini"),
				PoolName:   text.Plain("Gemini 4 Argon"),
			}
		case "3p-5h":
			pool := text.Msg(text.KeyQuotaThirdPartyModels)
			return Descriptor{
				Label:      text.Msg(text.KeyQuotaNamedHours, text.ArgText("name", pool), text.Int("count", 5)),
				GroupLabel: text.Msg(text.KeyQuotaThirdPartyModelsClaudeGptOss),
				PoolName:   pool,
			}
		case "3p-weekly":
			pool := text.Msg(text.KeyQuotaThirdPartyModels)
			return Descriptor{
				Label:      text.Msg(text.KeyQuotaNamedDays, text.ArgText("name", pool), text.Int("count", 7)),
				GroupLabel: text.Msg(text.KeyQuotaThirdPartyModelsClaudeGptOss),
				PoolName:   pool,
			}
		default:
			return Descriptor{Label: text.Plain(name)}
		}
	}
	switch name {
	case "primary", "five_hour":
		return Descriptor{Label: text.Msg(text.KeyQuotaHr, text.Int("count", 5))}
	case "secondary", "seven_day":
		return Descriptor{Label: text.Msg(text.KeyQuotaDays, text.Int("count", 7))}
	default:
		return Descriptor{Label: text.Plain(name)}
	}
}

func beijingDayIndex(ms int64) int64 {
	shifted := ms + beijingOffsetMs
	if shifted >= 0 {
		return shifted / msPerDay
	}
	return (shifted - msPerDay + 1) / msPerDay
}

// Clock returns HH:MM in Beijing time (UTC+8).
func Clock(ms int64) string {
	_, _, _, _, h, m := lists.CivilFromUnixMs(ms, BeijingOffsetMinutes)
	return pad2(h) + ":" + pad2(m)
}

// Freshness formats how old a quota observation is when >= 30 minutes or missing.
// Returns nil when the observation is under 30 minutes old.
func Freshness(observedMs, nowMs int64) *corev1.Text {
	if observedMs <= 0 {
		return text.Msg(text.KeyQuotaUnknownTime)
	}
	age := nowMs - observedMs
	if age < 0 {
		age = 0
	}
	mins := age / msPerMinute
	if mins < freshMinutesMax {
		return nil
	}
	if mins < 60 {
		return text.Msg(text.KeyQuotaOldMinutes, text.Int("count", mins))
	}
	return text.Msg(text.KeyQuotaOldHours, text.Int("count", age/msPerHour))
}

// ResetRelative formats the relative countdown until resetsAtMs, or nil if unset/past.
func ResetRelative(resetsAtMs, nowMs int64) *corev1.Text {
	if resetsAtMs <= 0 || resetsAtMs <= nowMs {
		return nil
	}
	mins := (resetsAtMs - nowMs) / msPerMinute
	if mins < 1 {
		return text.Msg(text.KeyQuotaResettingSoon)
	}
	if mins < 60 {
		return text.Msg(text.KeyQuotaResetsInMin, text.Int("count", mins))
	}
	if mins < 24*60 {
		hours := mins / 60
		rem := mins % 60
		return text.Msg(text.KeyQuotaResetsInHrMin, text.Int("count", hours), text.Str("detail", pad2(rem)))
	}
	days := mins / (24 * 60)
	hours := (mins % (24 * 60)) / 60
	return text.Msg(text.KeyQuotaResetsInDaysHr, text.Int("count", days), text.Int("detail", hours))
}

// ResetClock formats reset wall-clock time in Beijing time (today -> HH:MM, tomorrow -> 明天 HH:MM, other -> M/D HH:MM).
func ResetClock(resetsAtMs, nowMs int64) *corev1.Text {
	if resetsAtMs <= 0 || resetsAtMs <= nowMs {
		return nil
	}
	clock := Clock(resetsAtMs)
	today := beijingDayIndex(nowMs)
	target := beijingDayIndex(resetsAtMs)
	if target == today {
		return text.Plain(clock)
	}
	if target == today+1 {
		return text.Msg(text.KeyTimeDayClock, text.ArgText("day", text.Msg(text.KeyTimeTomorrow)), text.Str("clock", clock))
	}
	_, m, d, _, _, _ := lists.CivilFromUnixMs(resetsAtMs, BeijingOffsetMinutes)
	return text.Msg(
		text.KeyTimeDayClock,
		text.ArgText("day", text.Msg(text.KeyTimeMonthDay, text.Int("month", int64(m)), text.Int("day", int64(d)))),
		text.Str("clock", clock),
	)
}

// ReceivedAt formats "received at HH:MM" or with month/day when on a different Beijing calendar day.
func ReceivedAt(observedMs, nowMs int64, ok bool) *corev1.Text {
	if observedMs <= 0 {
		return nil
	}
	clock := Clock(observedMs)
	sameDay := beijingDayIndex(observedMs) == beijingDayIndex(nowMs)
	if ok {
		if sameDay {
			return text.Msg(text.KeyQuotaReceivedSuccess, text.Str("time", clock))
		}
		_, m, d, _, _, _ := lists.CivilFromUnixMs(observedMs, BeijingOffsetMinutes)
		return text.Msg(text.KeyQuotaReceivedSuccessDate, text.Int("month", int64(m)), text.Int("day", int64(d)), text.Str("time", clock))
	}
	if sameDay {
		return text.Msg(text.KeyQuotaReceived, text.Str("time", clock))
	}
	_, m, d, _, _, _ := lists.CivilFromUnixMs(observedMs, BeijingOffsetMinutes)
	return text.Msg(text.KeyQuotaReceivedDate, text.Int("month", int64(m)), text.Int("day", int64(d)), text.Str("time", clock))
}

func usageHintForAgent(agent v1.Agent) *corev1.Text {
	if agent == v1.Agent_AGENT_CLAUDE {
		return text.Msg(text.KeySettingsViewUsageInTheLocalCli)
	}
	return nil
}

type windowInfo struct {
	row         *corev1.QuotaRowView
	groupLabel  *corev1.Text
	poolName    *corev1.Text
	resetText   *corev1.Text
	usedPercent int32
	exhausted   bool
	pastReset   bool
	stale       bool
}

type cliData struct {
	section *corev1.QuotaCliSection
	rows    []*windowInfo
	tight   *windowInfo
}

func failureText(agentName, detail string) *corev1.Text {
	if detail != "" {
		return text.Msg(text.KeyQuotaFailure, text.Str("name", agentName), text.Str("detail", detail))
	}
	return text.Msg(text.KeyQuotaFailureNoReason, text.Str("name", agentName))
}

func buildGroupHeader(lead *corev1.Text, account, plan string, lastRecord bool) *corev1.Text {
	base := text.JoinLiteral(" · ", lead, text.Plain(account), text.Plain(plan))
	if lastRecord {
		return text.JoinLiteral("", base, text.Msg(text.KeyQuotaLastReading))
	}
	return base
}

func buildWindowInfo(agent v1.Agent, w *v1.QuotaWindow, nowMs int64, stale bool) *windowInfo {
	if w == nil {
		return nil
	}
	desc := WindowDescriptor(agent, w.Name)
	row := &corev1.QuotaRowView{
		WindowName: w.Name,
		Label:      desc.Label,
	}
	if w.UsedPercent == nil {
		row.Tone = corev1.QuotaTone_QUOTA_TONE_STALE
		return &windowInfo{
			row:        row,
			groupLabel: desc.GroupLabel,
			poolName:   desc.PoolName,
			stale:      true,
		}
	}
	used := int32(math.Round(*w.UsedPercent))
	if used < 0 {
		used = 0
	}
	if used > 100 {
		used = 100
	}
	rem := 100 - used
	exhausted := rem <= 0
	pastReset := w.ResetsAtMs > 0 && w.ResetsAtMs <= nowMs
	rowStale := stale || pastReset

	row.HasPercent = true
	row.RemainingPercent = rem

	switch {
	case rowStale:
		row.Tone = corev1.QuotaTone_QUOTA_TONE_STALE
	case exhausted:
		row.Tone = corev1.QuotaTone_QUOTA_TONE_FULL
	case used >= warningUsedPercent:
		row.Tone = corev1.QuotaTone_QUOTA_TONE_WARN
	default:
		row.Tone = corev1.QuotaTone_QUOTA_TONE_NORMAL
	}

	var leftText *corev1.Text
	if exhausted {
		leftText = text.Msg(text.KeyQuotaExhaustedQuota)
	} else {
		leftText = text.Msg(text.KeyQuotaLeft, text.Str("value", strconv.FormatInt(int64(rem), 10)))
	}

	var resetText, resetClockText, footnote *corev1.Text
	if pastReset {
		row.RemainingText = text.Msg(text.KeyQuotaAwaitingUpdate)
		resetText = text.Msg(text.KeyQuotaAwaitingUpdate)
		if !stale {
			footnote = text.Msg(
				text.KeyQuotaPreviouslyResetTimePassedButQuotaRecoveryIsUnconfirmed,
				text.ArgText("value", leftText),
			)
		}
	} else {
		row.RemainingText = leftText
	}
	if !pastReset && w.ResetsAtMs > nowMs {
		resetText = ResetRelative(w.ResetsAtMs, nowMs)
		resetClockText = ResetClock(w.ResetsAtMs, nowMs)
	}
	if stale && row.RemainingText != nil {
		row.RemainingText = text.Msg(text.KeyQuotaPreviously, text.ArgText("value", row.RemainingText))
	}
	var poolPart *corev1.Text
	if desc.PoolName != nil && !proto.Equal(desc.PoolName, desc.Label) {
		poolPart = desc.PoolName
	}
	row.MetaText = text.JoinLiteral(" · ", poolPart, resetText, resetClockText, footnote)

	return &windowInfo{
		row:         row,
		groupLabel:  desc.GroupLabel,
		poolName:    desc.PoolName,
		resetText:   resetText,
		usedPercent: used,
		exhausted:   exhausted,
		pastReset:   pastReset,
		stale:       rowStale,
	}
}

func orderedWindows(agent v1.Agent, windows []*v1.QuotaWindow, nowMs int64, stale bool) []*windowInfo {
	if len(windows) == 0 {
		return nil
	}
	byName := make(map[string]*v1.QuotaWindow, len(windows))
	for _, w := range windows {
		if w != nil && w.Name != "" && w.UsedPercent != nil {
			byName[w.Name] = w
		}
	}
	if len(byName) == 0 {
		return nil
	}

	known := KnownWindows(agent)
	seen := make(map[string]bool, len(byName))
	var out []*windowInfo
	for _, name := range known {
		if w, ok := byName[name]; ok {
			seen[name] = true
			if info := buildWindowInfo(agent, w, nowMs, stale); info != nil {
				out = append(out, info)
			}
		}
	}
	var extras []string
	for name := range byName {
		if !seen[name] {
			extras = append(extras, name)
		}
	}
	slices.Sort(extras)
	for _, name := range extras {
		if info := buildWindowInfo(agent, byName[name], nowMs, stale); info != nil {
			out = append(out, info)
		}
	}
	return out
}

func groupWindowRows(agent v1.Agent, rows []*windowInfo, account, plan string, lastRecord bool) []*corev1.QuotaWindowGroupView {
	if len(rows) == 0 {
		return nil
	}
	agentLead := text.Plain(agentDisplayName(agent))
	if agent != v1.Agent_AGENT_ANTIGRAVITY {
		out := make([]*corev1.QuotaRowView, len(rows))
		for i, r := range rows {
			out[i] = r.row
		}
		return []*corev1.QuotaWindowGroupView{{
			HeaderText: buildGroupHeader(agentLead, account, plan, lastRecord),
			Rows:       out,
		}}
	}
	var groups []*corev1.QuotaWindowGroupView
	index := make(map[string]int)
	for _, r := range rows {
		key := textKeyOrLiteral(r.groupLabel)
		if pos, ok := index[key]; ok {
			groups[pos].Rows = append(groups[pos].Rows, r.row)
			continue
		}
		lead := r.groupLabel
		if lead == nil {
			lead = agentLead
		}
		index[key] = len(groups)
		groups = append(groups, &corev1.QuotaWindowGroupView{
			HeaderText: buildGroupHeader(lead, account, plan, lastRecord),
			Rows:       []*corev1.QuotaRowView{r.row},
		})
	}
	return groups
}

func textKeyOrLiteral(t *corev1.Text) string {
	if t == nil {
		return ""
	}
	if t.Key != "" {
		return "k:" + t.Key
	}
	if t.Literal != "" {
		return "p:" + t.Literal
	}
	return ""
}

func tightestWindow(rows []*windowInfo) *windowInfo {
	var best *windowInfo
	for _, r := range rows {
		if r == nil || !r.row.HasPercent {
			continue
		}
		if best == nil || tightestScore(r) > tightestScore(best) {
			best = r
		}
	}
	return best
}

func tightestScore(r *windowInfo) int32 {
	if r == nil || !r.row.HasPercent {
		return -1000
	}
	score := r.usedPercent
	if r.stale {
		return score - 200
	}
	if r.exhausted {
		score += 500
	} else if r.usedPercent >= warningUsedPercent {
		score += 200
	}
	return score
}

func buildAccountGroup(agent v1.Agent, q *v1.AgentQuota, reachable bool, nowMs int64) (*corev1.QuotaAccountGroupView, []*windowInfo, *corev1.Text) {
	freshness := Freshness(q.ObservedMs, nowMs)
	failed := q.State == v1.QuotaState_QUOTA_STATE_FAILED
	waiting := q.State == v1.QuotaState_QUOTA_STATE_WAITING
	unsupported := q.State == v1.QuotaState_QUOTA_STATE_UNSUPPORTED
	stale := !reachable || failed || freshness != nil
	plan := lists.PlanName(agent, q.Plan)
	agentName := agentDisplayName(agent)

	rows := orderedWindows(agent, q.Windows, nowMs, stale)
	if len(rows) > 0 {
		grp := &corev1.QuotaAccountGroupView{
			Groups:        groupWindowRows(agent, rows, q.Account, plan, stale),
			FreshnessText: freshness,
			StatusText:    ReceivedAt(q.ObservedMs, nowMs, !failed && reachable && freshness == nil),
		}
		if failed {
			grp.ErrorText = failureText(agentName, q.Detail)
		}
		return grp, rows, nil
	}

	grp := &corev1.QuotaAccountGroupView{
		HeaderText: buildGroupHeader(text.Plain(agentName), q.Account, plan, false),
	}
	var summaryFallback *corev1.Text
	switch {
	case unsupported:
		grp.EmptyTitle = text.Msg(text.KeyQuotaQuotaLookupIsNotSupportedYet)
		grp.EmptyDetail = text.JoinLiteral(" ", text.Plain(q.Detail), usageHintForAgent(agent))
		summaryFallback = grp.EmptyTitle
	case failed:
		grp.EmptyTitle = failureText(agentName, q.Detail)
		grp.EmptyDetail = usageHintForAgent(agent)
		grp.EmptyIsError = true
		summaryFallback = grp.EmptyTitle
	case waiting:
		grp.EmptyTitle = text.Msg(text.KeyQuotaQuotaNotAvailableYet)
		if q.Detail != "" {
			grp.EmptyDetail = text.Plain(q.Detail)
		} else if agent == v1.Agent_AGENT_ANTIGRAVITY {
			grp.EmptyDetail = text.Msg(text.KeyQuotaAgyWaiting)
		} else {
			grp.EmptyDetail = text.Msg(text.KeyQuotaWaiting, text.Str("name", agentName))
		}
		summaryFallback = grp.EmptyDetail
	default:
		grp.EmptyTitle = text.Msg(text.KeyQuotaNoDataReceivedForThisQuota)
		grp.EmptyDetail = usageHintForAgent(agent)
		summaryFallback = grp.EmptyTitle
	}
	return grp, nil, summaryFallback
}

// MachineAgentOrder returns the ordered list of enabled CLIs installed/reported on a machine for quota display.
func MachineAgentOrder(meta *v1.MachineMeta) []v1.Agent {
	var out []v1.Agent
	seen := make(map[v1.Agent]bool)
	for _, info := range lists.MachineVersions(meta) {
		a := info.Agent
		if a == v1.Agent_AGENT_UNSPECIFIED || seen[a] || lists.IsAgentDisabled(meta, a) {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	if meta != nil {
		for _, q := range meta.Quotas {
			if q == nil || q.Agent == v1.Agent_AGENT_UNSPECIFIED || seen[q.Agent] || lists.IsAgentDisabled(meta, q.Agent) {
				continue
			}
			seen[q.Agent] = true
			out = append(out, q.Agent)
		}
	}
	if len(out) == 0 && meta != nil && len(meta.DisabledAgents) > 0 {
		// Safety fallback matching daemon invariant: never leave zero enabled CLIs.
		for _, info := range lists.MachineVersions(meta) {
			if info.Agent != v1.Agent_AGENT_UNSPECIFIED && !seen[info.Agent] {
				seen[info.Agent] = true
				out = append(out, info.Agent)
			}
		}
	}
	return out
}

func agentDisplayName(a v1.Agent) string {
	info := lists.AgentInfo(a)
	if info.Name != "" {
		return info.Name
	}
	return strconv.Itoa(int(a))
}

func buildCliData(m *lists.Machine, filterAgent v1.Agent, nowMs int64) []cliData {
	if m == nil || m.Meta == nil {
		return nil
	}
	reachable := lists.MachineReachable(m)
	byAgent := make(map[v1.Agent][]*v1.AgentQuota)
	for _, q := range m.Meta.Quotas {
		if q == nil || q.Agent == v1.Agent_AGENT_UNSPECIFIED {
			continue
		}
		byAgent[q.Agent] = append(byAgent[q.Agent], q)
	}

	var agents []v1.Agent
	if filterAgent != v1.Agent_AGENT_UNSPECIFIED {
		agents = []v1.Agent{filterAgent}
	} else {
		agents = MachineAgentOrder(m.Meta)
	}

	out := make([]cliData, 0, len(agents))
	for _, agent := range agents {
		entries := byAgent[agent]
		agentName := agentDisplayName(agent)
		sec := &corev1.QuotaCliSection{
			Agent:     agent,
			AgentName: agentName,
		}
		if len(entries) == 0 {
			title := text.Msg(text.KeyQuotaQuotaLookupIsNotSupportedYet)
			sec.Accounts = []*corev1.QuotaAccountGroupView{{
				HeaderText:  text.Plain(agentName),
				EmptyTitle:  title,
				EmptyDetail: usageHintForAgent(agent),
			}}
			sec.SummaryPrimaryText = title
			out = append(out, cliData{section: sec})
			continue
		}

		var allRows []*windowInfo
		var firstFallback *corev1.Text
		for i, q := range entries {
			grp, rows, fallback := buildAccountGroup(agent, q, reachable, nowMs)
			sec.Accounts = append(sec.Accounts, grp)
			allRows = append(allRows, rows...)
			if i == 0 {
				firstFallback = fallback
			}
		}

		var tight *windowInfo
		if len(allRows) > 0 {
			tight = tightestWindow(allRows)
			lineLabel := tight.poolName
			if lineLabel == nil {
				lineLabel = tight.row.Label
			}
			sec.SummaryPrimaryText = tight.row.RemainingText
			sec.SummaryPrimaryWarn = tight.row.Tone == corev1.QuotaTone_QUOTA_TONE_WARN || tight.row.Tone == corev1.QuotaTone_QUOTA_TONE_FULL
			if tight.exhausted && !tight.stale && !tight.pastReset && tight.resetText != nil {
				sec.SummaryWindowText = tight.resetText
			} else {
				sec.SummaryWindowText = lineLabel
			}
		} else {
			sec.SummaryPrimaryText = firstFallback
		}
		out = append(out, cliData{section: sec, rows: allRows, tight: tight})
	}
	return out
}

// BuildCliSections computes quota sections for all relevant CLIs on a machine.
// If filterAgent is specified, only that CLI is returned.
func BuildCliSections(m *lists.Machine, filterAgent v1.Agent, nowMs int64) []*corev1.QuotaCliSection {
	data := buildCliData(m, filterAgent, nowMs)
	if len(data) == 0 {
		return nil
	}
	sections := make([]*corev1.QuotaCliSection, len(data))
	for i, d := range data {
		sections[i] = d.section
	}
	return sections
}

// MachineCardItems returns compact active quota items for a machine list card.
func MachineCardItems(m *lists.Machine, nowMs int64) []*corev1.MachineCardQuotaItem {
	var items []*corev1.MachineCardQuotaItem
	for _, d := range buildCliData(m, v1.Agent_AGENT_UNSPECIFIED, nowMs) {
		t := d.tight
		if t == nil || !t.row.HasPercent || t.stale || t.pastReset {
			continue
		}
		rem := t.row.RemainingPercent
		var valTxt *corev1.Text
		if t.exhausted {
			rem = 0
			valTxt = text.Msg(text.KeyQuotaExhaustedQuota)
		} else {
			valTxt = text.Msg(text.KeyQuotaLeft, text.Str("value", strconv.FormatInt(int64(rem), 10)))
		}
		items = append(items, &corev1.MachineCardQuotaItem{
			Agent:            d.section.Agent,
			AgentName:        d.section.AgentName,
			RemainingPercent: rem,
			Exhausted:        t.exhausted,
			Warn:             t.row.Tone == corev1.QuotaTone_QUOTA_TONE_WARN || t.row.Tone == corev1.QuotaTone_QUOTA_TONE_FULL,
			ValueText:        valTxt,
		})
	}
	return items
}

// Banner computes the global account quota warning/exhausted banner across machines.
// Returns nil when no reachable non-stale window is >= 80% used.
func Banner(machines []*lists.Machine, nowMs int64) *corev1.QuotaBannerView {
	type candidate struct {
		score  int32
		banner *corev1.QuotaBannerView
	}
	var best *candidate
	for _, m := range machines {
		if !lists.MachineReachable(m) {
			continue
		}
		for _, d := range buildCliData(m, v1.Agent_AGENT_UNSPECIFIED, nowMs) {
			for _, r := range d.rows {
				if !r.row.HasPercent || r.stale || r.usedPercent < warningUsedPercent {
					continue
				}
				sev := corev1.QuotaBannerSeverity_QUOTA_BANNER_SEVERITY_WARN
				key := text.KeyQuotaWarning
				score := r.usedPercent
				if r.exhausted {
					sev = corev1.QuotaBannerSeverity_QUOTA_BANNER_SEVERITY_FULL
					key = text.KeyQuotaExhausted
					score += 1000
				}
				winText := r.poolName
				if winText == nil {
					winText = r.row.Label
				}
				msg := text.Msg(
					key,
					text.Str("name", d.section.AgentName),
					text.ArgText("window", winText),
				)
				if best == nil || score > best.score {
					best = &candidate{
						score: score,
						banner: &corev1.QuotaBannerView{
							Severity:   sev,
							Message:    msg,
							MachineId:  m.ID,
							Agent:      d.section.Agent,
							WindowName: r.row.WindowName,
						},
					}
				}
			}
		}
	}
	if best == nil {
		return nil
	}
	return best.banner
}

func pad2[T ~int | ~int32 | ~int64](v T) string {
	if v < 10 && v >= 0 {
		return "0" + strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatInt(int64(v), 10)
}
