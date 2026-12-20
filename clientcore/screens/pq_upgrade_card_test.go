package screens

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// Removing an unready device from the upgrade card drops it from the account,
// so every shell asks first, with the wording of the device management page.
func TestPQUpgradeCardUnreadyDeviceCarriesRemoveConfirmation(t *testing.T) {
	vc := SecurityViewContext{
		SelfDeviceID: "self",
		Devices: []*world.SyncDevice{
			{DeviceID: "self", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT},
			{DeviceID: "old-phone", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT},
		},
		PQReadiness: security.PQReadinessInfo{
			Known: true, RelaySupported: true, ReadyCount: 1, TotalCount: 2,
			UnreadyDeviceIDs: []string{"old-phone"},
		},
	}
	card := buildPQUpgradeCard(&SecurityUIState{}, vc, true, false)
	if card == nil || len(card.UnreadyDevices) != 1 {
		t.Fatalf("card = %+v", card)
	}
	dev := card.UnreadyDevices[0]
	if !dev.CanRemove || dev.RemoveConfirmTitle == nil || dev.RemoveConfirmText == nil || dev.RemoveConfirmOk == nil {
		t.Fatalf("removable unready device lacks its confirmation: %+v", dev)
	}
	busy := buildPQUpgradeCard(&SecurityUIState{SecBusy: true}, vc, true, false)
	if d := busy.UnreadyDevices[0]; d.CanRemove || d.RemoveConfirmTitle != nil {
		t.Fatalf("a device that cannot be removed carries a confirmation: %+v", d)
	}
}

// A successor's offer made before the upgrade carries no PQ keys, so the card
// must not offer the upgrade while one is outstanding.
func TestPQUpgradeCardBlockedByOutstandingHandoffOffer(t *testing.T) {
	vc := SecurityViewContext{
		SelfDeviceID: "self",
		Devices: []*world.SyncDevice{
			{DeviceID: "self", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true},
			{DeviceID: "successor", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Meta: &v1.DeviceMeta{HandoffRecoveryEd: make([]byte, 32)}},
		},
		PQReadiness: security.PQReadinessInfo{Known: true, RelaySupported: true, ReadyCount: 2, TotalCount: 2},
	}
	if card := buildPQUpgradeCard(&SecurityUIState{}, vc, true, false); card.CanStartUpgrade {
		t.Fatal("upgrade offered while a handoff offer is outstanding")
	}
	vc.Devices[1].Meta = &v1.DeviceMeta{}
	if card := buildPQUpgradeCard(&SecurityUIState{}, vc, true, false); !card.CanStartUpgrade {
		t.Fatal("upgrade not offered without a handoff offer")
	}
}

// Members get no upgrade controls, but see the enabled status once the
// account is on PQ states.
func TestPQUpgradeCardMemberSeesOnlyEnabledStatus(t *testing.T) {
	vc := SecurityViewContext{
		SelfDeviceID: "self",
		PQReadiness:  security.PQReadinessInfo{Known: true, RelaySupported: true, ReadyCount: 2, TotalCount: 2},
	}
	if card := buildPQUpgradeCard(&SecurityUIState{}, vc, false, false); card != nil {
		t.Fatalf("member sees an upgrade card before the upgrade: %+v", card)
	}
	vc.PQEnabled = true
	card := buildPQUpgradeCard(&SecurityUIState{}, vc, false, false)
	if card == nil || !card.Visible || !card.Upgraded || card.StatusText == nil || card.CanStartUpgrade || len(card.UnreadyDevices) != 0 {
		t.Fatalf("member card after the upgrade = %+v", card)
	}
}
