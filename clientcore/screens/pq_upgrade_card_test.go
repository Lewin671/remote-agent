package screens

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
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

// The card says which devices hold up the upgrade and which are ready: the
// unready ones most recently online first, each with when it was last online
// so an abandoned one is easy to spot, and the ready ones in their own list.
// A computer's last online time comes from the machine list (the directory
// leaves it at zero), and one that is online now counts as seen just now.
func TestPQUpgradeCardGroupsDevicesByReadiness(t *testing.T) {
	const now = int64(1_800_000_000_000)
	const day = int64(86_400_000)
	machines := map[string]struct {
		name     string
		lastSeen int64
		online   bool
	}{
		"laptop":    {"Laptop", now - 3*day, false},
		"desk":      {"Desk", now - 10*day, true},
		"build-box": {"Build box", now - 20*day, true},
	}
	vc := SecurityViewContext{
		NowMs:        now,
		SelfDeviceID: "self",
		Devices: []*world.SyncDevice{
			{DeviceID: "self", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, LastSeenMs: now - 30*day, Meta: &v1.DeviceMeta{Name: "Mine"}},
			{DeviceID: "old-phone", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, LastSeenMs: now - 40*day, Meta: &v1.DeviceMeta{Name: "Old phone"}},
			{DeviceID: "tablet", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, LastSeenMs: now - 5*60_000, Meta: &v1.DeviceMeta{Name: "Tablet"}},
			{DeviceID: "laptop", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE},
			{DeviceID: "desk", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE},
			{DeviceID: "build-box", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE},
		},
		MachineDisplayName: func(id string) string { return machines[id].name },
		MachineLastSeen: func(id string) (int64, bool) {
			m := machines[id]
			return m.lastSeen, m.online
		},
		PQReadiness: security.PQReadinessInfo{
			Known: true, RelaySupported: true, ReadyCount: 3, TotalCount: 7,
			ReadyDeviceIDs:   []string{"laptop", "self", "desk"},
			UnreadyDeviceIDs: []string{"old-phone", "gone-member", "tablet", "build-box"},
		},
	}
	type row struct {
		id, name string
		sub      *corev1.Text
	}
	ready := text.Msg(text.KeySecurityPqUpgradeDeviceReady)
	tests := []struct {
		name  string
		rows  func(*corev1.PqUpgradeCardView) []*corev1.PqUpgradeUnreadyDeviceView
		title func(*corev1.PqUpgradeCardView) *corev1.Text
		want  []row
		head  *corev1.Text
	}{
		{
			name:  "unready, most recently online first",
			rows:  (*corev1.PqUpgradeCardView).GetUnreadyDevices,
			title: (*corev1.PqUpgradeCardView).GetUnreadySectionTitle,
			head:  text.Msg(text.KeySecurityPqUpgradeUnreadySection, text.Int("count", 4)),
			want: []row{
				{"build-box", "Build box", text.Msg(text.KeyTimeJustNow)},
				{"tablet", "Tablet", text.Msg(text.KeyTimeMinutesAgo, text.Int("count", 5))},
				{"old-phone", "Old phone", text.Time(now-40*day, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE)},
				{"gone-member", "gone-mem", text.Msg(text.KeySettingsNoRecord)},
			},
		},
		{
			name:  "ready, this device first",
			rows:  (*corev1.PqUpgradeCardView).GetReadyDevices,
			title: (*corev1.PqUpgradeCardView).GetReadySectionTitle,
			head:  text.Msg(text.KeySecurityPqUpgradeReadySection, text.Int("count", 3)),
			want: []row{
				{"self", "Mine", text.JoinLiteral(" · ", text.Msg(text.KeySecurityThisDevice), ready)},
				{"desk", "Desk", ready},
				{"laptop", "Laptop", ready},
			},
		},
	}
	card := buildPQUpgradeCard(&SecurityUIState{}, vc, true, false)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.title(card); !proto.Equal(got, tc.head) {
				t.Errorf("section title = %v, want %v", got, tc.head)
			}
			got := tc.rows(card)
			if len(got) != len(tc.want) {
				t.Fatalf("rows = %v, want %d", got, len(tc.want))
			}
			for i, w := range tc.want {
				g := got[i]
				if g.DeviceId != w.id || g.DisplayName.GetLiteral() != w.name || !proto.Equal(g.Subtitle, w.sub) {
					t.Errorf("row %d = %s %q %v, want %s %q %v", i, g.DeviceId, g.DisplayName.GetLiteral(), g.Subtitle, w.id, w.name, w.sub)
				}
			}
		})
	}
	for _, d := range card.ReadyDevices {
		if d.CanRemove || d.RemoveConfirmTitle != nil {
			t.Errorf("ready device %s offers removal", d.DeviceId)
		}
	}
}
