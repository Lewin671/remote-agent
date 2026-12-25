package app

import (
	"cmp"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// openedPage is a page that shows what only a computer can say.
type openedPage struct {
	kind openedPageKind
	id   string // the computer's; on a session page the session's
}

type openedPageKind uint8

const (
	pageMachineSettings openedPageKind = iota + 1
	pageMachineStatus
	pageUsage
	pageSession
)

// canAsk reports whether a computer can be asked something now.
func (m *Model) canAsk(machineID string) bool {
	return m.state.World.Connection == lists.ConnConnected && lists.MachineReachable(m.findMachine(machineID))
}

// pageMachine is the computer an opened page is about: none for a session that
// is not known yet.
func (c *Core) pageMachine(page openedPage) string {
	if page.kind != pageSession {
		return page.id
	}
	if sess := c.m.sync.SessionEntry(page.id); sess != nil {
		return sess.MachineID
	}
	return ""
}

// readForPage asks the computer for what an opened page shows. A page can be
// there before the connection is, as after a reload, and its computer can be
// away: the page then waits, and asks once the computer can be reached.
func (c *Core) readForPage(ctx *sync.StepContext, page openedPage) {
	machineID := c.pageMachine(page)
	if !c.m.canAsk(machineID) {
		c.m.waitingPages[page] = true
		return
	}
	delete(c.m.waitingPages, page)
	switch page.kind {
	case pageMachineSettings:
		for _, agent := range lists.MachineInstalledAgents(c.m.findMachine(machineID).Meta) {
			c.m.maybeFetchMachineConfig(ctx, machineID, agent)
		}
		if se := c.m.state.MachineSettings[machineID]; se == nil || (!se.Loading && !se.Loaded) {
			c.submitGetSettings(ctx, machineID)
		}
	case pageUsage:
		p := c.m.lastUsageParams[machineID]
		c.fetchUsage(ctx, machineID, p.GetPreset(), p.GetCustomStartMs(), p.GetCustomEndMs())
		return
	case pageSession:
		c.m.maybeFetchMachineConfig(ctx, machineID, c.m.sync.SessionEntry(page.id).Info.GetAgent())
	}
	c.maybeFetchUsage(ctx, machineID, v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS)
}

// readForWaitingPages asks for the pages whose computer can be reached by now.
func (c *Core) readForWaitingPages(effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	var ready []openedPage
	for page := range c.m.waitingPages {
		if c.m.canAsk(c.pageMachine(page)) {
			ready = append(ready, page)
		}
	}
	if len(ready) == 0 {
		return
	}
	slices.SortFunc(ready, func(a, b openedPage) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.id, b.id))
	})
	c.runSyncStep(effects, dirty, func(ctx *sync.StepContext) {
		for _, page := range ready {
			c.readForPage(ctx, page)
		}
	})
}
