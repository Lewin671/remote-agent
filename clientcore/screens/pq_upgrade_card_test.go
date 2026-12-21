package screens

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/text"
	"google.golang.org/protobuf/proto"
)

// BuildAccountSecurity reports read-only post-quantum protection status in real
// mode for both managers and ordinary members, and omits it in demo mode.
func TestBuildAccountSecurityPQProtectionStatus(t *testing.T) {
	want := text.Msg(text.KeySecurityPqUpgradeEnabled)

	for _, tc := range []struct {
		name      string
		isManager bool
		isDemo    bool
		headIsPQ  bool
		wantNil   bool
	}{
		{name: "real manager on PQ head", isManager: true, isDemo: false, headIsPQ: true, wantNil: false},
		{name: "real member on PQ head", isManager: false, isDemo: false, headIsPQ: true, wantNil: false},
		{name: "unloaded or v3 catch-up head", isManager: true, isDemo: false, headIsPQ: false, wantNil: true},
		{name: "demo manager", isManager: true, isDemo: true, headIsPQ: true, wantNil: true},
		{name: "demo member", isManager: false, isDemo: true, headIsPQ: true, wantNil: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vc := SecurityViewContext{
				SyncLoaded:    true,
				SyncIsManager: tc.isManager,
				IsDemo:        tc.isDemo,
				HeadIsPQ:      tc.headIsPQ,
			}
			vm := BuildAccountSecurity(&SecurityUIState{}, vc)
			if tc.wantNil {
				if vm.PqProtectionStatus != nil {
					t.Fatalf("PqProtectionStatus = %v, want nil", vm.PqProtectionStatus)
				}
				return
			}
			if !proto.Equal(vm.PqProtectionStatus, want) {
				t.Fatalf("PqProtectionStatus = %v, want %v", vm.PqProtectionStatus, want)
			}
		})
	}
}
