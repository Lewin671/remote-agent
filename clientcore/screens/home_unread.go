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

// unreadContentBanners warns, once per reachable machine and enabled CLI the
// daemon reports content of that it could not read, that the chat may be
// incomplete. Nothing in a shell switches on this kind.
func unreadContentBanners(machines []*lists.Machine) []*corev1.BannerView {
	var out []*corev1.BannerView
	for _, m := range machines {
		if m == nil || m.Meta == nil || m.Archived || !lists.MachineReachable(m) {
			continue
		}
		seen := map[v1.Agent]bool{}
		for _, info := range lists.MachineVersions(m.Meta) {
			a := lists.EffectiveAgent(info.Agent)
			if !info.UnreadContent || seen[a] || lists.IsAgentDisabled(m.Meta, a) {
				continue
			}
			seen[a] = true
			caps := lists.AgentInfo(a)
			msg := text.Msg(text.KeyHomeUnreadContentBanner, text.Str("machine", lists.MachineName(m, m.ID)), text.Str("agent", caps.Name))
			b := bannerView(bannerUnreadContent+":"+m.ID+":"+caps.ID, true, false, false, msg, nil, corev1.BannerAction_BANNER_ACTION_UNSPECIFIED)
			b.ShowInSidebar = true
			out = append(out, b)
		}
	}
	return out
}
