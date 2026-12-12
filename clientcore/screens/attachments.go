package screens

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
)

// machineOnlineReady unifies live send/attachment reachability across session
// header/actions and new_session, consistently honoring DisplayGrace and Removed.
func machineOnlineReady(
	conn lists.ConnectionKind,
	displayGrace bool,
	computerOnline bool,
	unlinked bool,
	protocolMismatch bool,
	accountControlLost bool,
	removed bool,
) bool {
	return (conn == lists.ConnConnected || displayGrace) &&
		computerOnline && !unlinked && !protocolMismatch && !accountControlLost && !removed
}
