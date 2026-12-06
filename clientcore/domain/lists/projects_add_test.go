package lists

import (
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// Guards against re-adding a hidden project (no machine named) wiping its saved
// machine and per-agent settings.
func TestPlanAddProject(t *testing.T) {
	saved := func(hidden bool) *World {
		p := &v1.ProjectPrefs{Settings: []*v1.ProjectSettings{{Path: "/repo", MachineId: "m-1"}}}
		if hidden {
			p.Hidden = []*v1.ProjectPref{{Path: "/repo"}}
		}
		return &World{Prefs: p}
	}
	cases := []struct {
		name      string
		w         *World
		machineID string
		wantKind  PrefsOpKind
		wantNil   bool
		wantMoved string
	}{
		{name: "new project without machine", w: &World{}, wantKind: PrefsOpSetSettings},
		{name: "re-add hidden without machine keeps settings", w: saved(true), wantKind: PrefsOpUnhide},
		{name: "visible without machine is a no-op", w: saved(false), wantNil: true},
		{name: "same machine visible is a no-op", w: saved(false), machineID: "m-1", wantNil: true},
		{name: "other machine moves", w: saved(true), machineID: "m-2", wantKind: PrefsOpSetSettings, wantMoved: "m-2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			op := PlanAddProject(tc.w, tc.machineID, "/repo")
			if tc.wantNil {
				if op != nil {
					t.Fatalf("op = %+v, want nil", op)
				}
				return
			}
			if op == nil || op.Kind != tc.wantKind {
				t.Fatalf("op = %+v, want kind %v", op, tc.wantKind)
			}
			if tc.wantMoved != "" && (op.SetSettings == nil || !op.SetSettings.Moved || op.SetSettings.MachineID != tc.wantMoved) {
				t.Fatalf("SetSettings = %+v, want move to %q", op.SetSettings, tc.wantMoved)
			}
		})
	}
}
