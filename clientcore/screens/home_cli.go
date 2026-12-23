package screens

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// bannerUnreadContent prefixes the kind of each unread-content banner. The
// shells key banners by kind, so every machine and CLI pair needs its own.
const bannerUnreadContent = "unread_content"

// bannerCheckFailed is the same for a CLI version that failed the daemon's
// automatic check.
const bannerCheckFailed = "check_failed"

// cliBanners warns, once per reachable machine and enabled CLI, that the
// chat may be incomplete as the daemon could not read content of that CLI,
// or else that its version failed the daemon's check. Nothing in a shell
// switches on these kinds.
func cliBanners(machines []*lists.Machine) []*corev1.BannerView {
	var out []*corev1.BannerView
	for _, m := range machines {
		if m == nil || m.Meta == nil || m.Archived || !lists.MachineReachable(m) {
			continue
		}
		seen := map[v1.Agent]bool{}
		for _, info := range lists.MachineVersions(m.Meta) {
			a := lists.EffectiveAgent(info.Agent)
			if !info.UnreadContent && !info.CheckFailed || seen[a] || lists.IsAgentDisabled(m.Meta, a) {
				continue
			}
			seen[a] = true
			caps := lists.AgentInfo(a)
			kind, key := bannerUnreadContent, text.KeyHomeUnreadContentBanner
			if !info.UnreadContent {
				kind, key = bannerCheckFailed, text.KeyHomeCheckFailedBanner
			}
			msg := text.Msg(key, text.Str("machine", lists.MachineName(m, m.ID)), text.Str("agent", caps.Name))
			b := bannerView(kind+":"+m.ID+":"+caps.ID, true, false, false, msg, nil, corev1.BannerAction_BANNER_ACTION_UNSPECIFIED)
			b.ShowInSidebar = true
			out = append(out, b)
		}
	}
	return out
}
