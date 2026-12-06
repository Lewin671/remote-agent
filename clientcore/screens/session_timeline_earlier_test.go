package screens

import (
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
)

// Guards against offering "load earlier" for a retired (unreadable) history or
// while the session has an error, whichever pagination branch would apply.
func TestTimelineCanLoadEarlierNeverForRetiredOrErrored(t *testing.T) {
	cases := []struct {
		name string
		in   world.SessionSnapshot
		want bool
	}{
		{"gap at window start", world.SessionSnapshot{Found: true, HasGap: true, LastSeq: 10}, true},
		{"older pages on server", world.SessionSnapshot{Found: true, WindowStartSeq: 5, LastSeq: 10}, true},
		{"retired with gap", world.SessionSnapshot{Found: true, HasGap: true, LastSeq: 10, Retired: true}, false},
		{"retired with older pages", world.SessionSnapshot{Found: true, WindowStartSeq: 5, LastSeq: 10, Retired: true}, false},
		{"errored with gap", world.SessionSnapshot{Found: true, HasGap: true, LastSeq: 10, Error: world.PlainReason("boom")}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tl, _ := buildSessionTimeline(tc.in, &State{State: &world.State{}}, &lists.Session{}, &lists.Machine{}, &corev1.SessionHeaderView{}, lists.AgentCapabilities{}, &corev1.SessionWindowRequest{}, &SessionUIState{})
			if got := tl.GetCanLoadEarlier(); got != tc.want {
				t.Fatalf("CanLoadEarlier = %v, want %v", got, tc.want)
			}
		})
	}
}
