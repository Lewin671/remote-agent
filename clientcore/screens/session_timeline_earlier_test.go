package screens

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func makeTimelineUserEvents(fromSeq, count uint64) []*v1.Event {
	out := make([]*v1.Event, 0, count)
	for i := uint64(0); i < count; i++ {
		seq := fromSeq + i
		out = append(out, &v1.Event{
			Seq:  seq,
			Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "msg"}},
		})
	}
	return out
}

// Guards against offering "load earlier" for a retired (unreadable) history or
// while the session has an error, whichever pagination branch would apply.
func TestTimelineCanLoadEarlierNeverForRetiredOrErrored(t *testing.T) {
	cases := []struct {
		name string
		in   world.SessionSnapshot
		want bool
	}{
		{"gap at window start", world.SessionSnapshot{Found: true, Loaded: true, HasGap: true, LastSeq: 10}, true},
		{"older pages on server", world.SessionSnapshot{Found: true, Loaded: true, WindowStartSeq: 5, LastSeq: 10}, true},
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

func TestTimelineEarlierAndBannerProjection(t *testing.T) {
	tailEvents := makeTimelineUserEvents(91, 10)
	longEvents := makeTimelineUserEvents(1, 100)

	cases := []struct {
		name            string
		in              world.SessionSnapshot
		wantLoading     bool
		wantCanLoad     bool
		wantCanAuto     bool
		wantTopKey      string
		wantTopRetry    bool
		wantBottomKey   string
		wantBottomRetry bool
		wantNoticeKey   string
		wantReveal      corev1.SessionTimelineRevealState
	}{
		{
			name:        "local window truncated offers load and auto-load",
			in:          world.SessionSnapshot{Found: true, Loaded: true, WindowStartSeq: 1, Events: longEvents},
			wantCanLoad: true,
			wantCanAuto: true,
			wantReveal:  corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL,
		},
		{
			name:        "server earlier pages offer load and auto-load",
			in:          world.SessionSnapshot{Found: true, Loaded: true, WindowStartSeq: 91, Events: tailEvents},
			wantCanLoad: true,
			wantCanAuto: true,
			wantReveal:  corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL,
		},
		{
			name:        "upward pagination in flight marks loading_earlier",
			in:          world.SessionSnapshot{Found: true, Loaded: true, WindowStartSeq: 91, LoadingEarlier: true, Events: tailEvents},
			wantLoading: true,
			wantReveal:  corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL,
		},
		{
			name:        "cache backfill in flight marks loading_earlier and tail reveal",
			in:          world.SessionSnapshot{Found: true, Backfilling: true, TailRequested: true, Events: tailEvents},
			wantLoading: true,
			wantReveal:  corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_TAIL,
		},
		{
			name:        "network tail-first prefix fetch with tail rows marks loading_earlier",
			in:          world.SessionSnapshot{Found: true, TailRequested: true, Fetching: true, HasGap: true, Events: tailEvents},
			wantLoading: true,
			wantReveal:  corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_TAIL,
		},
		{
			name:       "initial tail fetch with no rows yet is not loading_earlier",
			in:         world.SessionSnapshot{Found: true, TailRequested: true, Fetching: true, Loading: true, HasGap: true},
			wantReveal: corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_WAIT,
		},
		{
			name:       "short session reconnect tail catch-up is not loading_earlier",
			in:         world.SessionSnapshot{Found: true, WindowStartSeq: 1, HasGap: true, Fetching: true, Events: tailEvents},
			wantReveal: corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_TAIL,
		},
		{
			name:         "earlier fetch error shows top retry banner even when offline and pauses auto-load",
			in:           world.SessionSnapshot{Found: true, Loaded: true, WindowStartSeq: 91, Conn: lists.ConnOffline, FetchError: world.Reason{Kind: world.ReasonHistoryLoadFailed}, FetchErrorIsEarlier: true, Events: tailEvents},
			wantTopKey:   text.KeyErrorsHistoryCouldNotContinueLoadingRetry,
			wantTopRetry: true,
			wantReveal:   corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL,
		},
		{
			name:            "tail fetch error with earlier pages shows bottom retry banner, keeps click load, pauses auto-load",
			in:              world.SessionSnapshot{Found: true, WindowStartSeq: 91, HasGap: true, Conn: lists.ConnOffline, FetchError: world.Reason{Kind: world.ReasonHistoryLoadFailed}, FetchErrorIsEarlier: false, Events: tailEvents},
			wantCanLoad:     true,
			wantCanAuto:     false,
			wantBottomKey:   text.KeyErrorsHistoryCouldNotContinueLoadingRetry,
			wantBottomRetry: true,
			wantReveal:      corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL,
		},
		{
			name:            "fatal decrypt error shows retryable bottom banner and blocks load earlier",
			in:              world.SessionSnapshot{Found: true, WindowStartSeq: 91, Error: world.Reason{Kind: world.ReasonInvalidCiphertext}, Events: tailEvents},
			wantBottomKey:   text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed,
			wantBottomRetry: true,
			wantReveal:      corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL,
		},
		{
			name:            "retired history shows unreadable notice and non-retryable bottom banner",
			in:              world.SessionSnapshot{Found: true, Retired: true, Error: world.Reason{Kind: world.ReasonHistoryKeysUnavailable}},
			wantNoticeKey:   text.KeySessionHistoryUnreadable,
			wantBottomKey:   text.KeyErrorsHistoryKeysUnavailableRecordsFromBeforeRecoveryCannotBe,
			wantBottomRetry: false,
			wantReveal:      corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL,
		},
		{
			name:          "unavailable count projects unified history notice without error banners",
			in:            world.SessionSnapshot{Found: true, Loaded: true, WindowStartSeq: 1, UnavailableCount: 3, Events: tailEvents},
			wantNoticeKey: text.KeySessionHistoryUnavailable,
			wantReveal:    corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL,
		},
		{
			name:       "first read that failed leaves the retry to what stands for the history",
			in:         world.SessionSnapshot{Found: true, HasGap: true, FetchError: world.Reason{Kind: world.ReasonHistoryLoadFailed}},
			wantReveal: corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_WAIT,
		},
		{
			name:       "retrying corrupt cache with empty rows requests reveal reset",
			in:         world.SessionSnapshot{Found: true, RetryingCorruptCache: true, Fetching: true, Loading: true},
			wantReveal: corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_RESET,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tl, _ := buildSessionTimeline(tc.in, &State{State: &world.State{}}, &lists.Session{}, &lists.Machine{}, &corev1.SessionHeaderView{}, lists.AgentCapabilities{}, nil, &SessionUIState{})
			if tl.GetLoadingEarlier() != tc.wantLoading {
				t.Errorf("LoadingEarlier = %v, want %v", tl.GetLoadingEarlier(), tc.wantLoading)
			}
			if tc.wantLoading && tl.GetLoadingEarlierLabel().GetKey() != text.KeySessionLoadingEarlier {
				t.Errorf("LoadingEarlierLabel = %+v, want %q", tl.GetLoadingEarlierLabel(), text.KeySessionLoadingEarlier)
			}
			if tl.GetCanLoadEarlier() != tc.wantCanLoad {
				t.Errorf("CanLoadEarlier = %v, want %v", tl.GetCanLoadEarlier(), tc.wantCanLoad)
			}
			if tc.wantCanLoad && tl.GetLoadEarlierLabel().GetKey() != text.KeySessionLoadEarlierMessages {
				t.Errorf("LoadEarlierLabel = %+v, want %q", tl.GetLoadEarlierLabel(), text.KeySessionLoadEarlierMessages)
			}
			if tl.GetCanAutoLoadEarlier() != tc.wantCanAuto {
				t.Errorf("CanAutoLoadEarlier = %v, want %v", tl.GetCanAutoLoadEarlier(), tc.wantCanAuto)
			}
			if got := tl.GetTopBanner().GetText().GetKey(); got != tc.wantTopKey {
				t.Errorf("TopBanner.Text.Key = %q, want %q", got, tc.wantTopKey)
			}
			if tl.GetTopBanner().GetCanRetry() != tc.wantTopRetry {
				t.Errorf("TopBanner.CanRetry = %v, want %v", tl.GetTopBanner().GetCanRetry(), tc.wantTopRetry)
			}
			if got := tl.GetBottomBanner().GetText().GetKey(); got != tc.wantBottomKey {
				t.Errorf("BottomBanner.Text.Key = %q, want %q", got, tc.wantBottomKey)
			}
			if tl.GetBottomBanner().GetCanRetry() != tc.wantBottomRetry {
				t.Errorf("BottomBanner.CanRetry = %v, want %v", tl.GetBottomBanner().GetCanRetry(), tc.wantBottomRetry)
			}
			if got := tl.GetHistoryNotice().GetKey(); got != tc.wantNoticeKey {
				t.Errorf("HistoryNotice.Key = %q, want %q", got, tc.wantNoticeKey)
			}
			if tl.GetRevealState() != tc.wantReveal {
				t.Errorf("RevealState = %v, want %v", tl.GetRevealState(), tc.wantReveal)
			}
		})
	}
}
