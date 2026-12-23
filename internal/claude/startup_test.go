package claude

import "testing"

// The cursor starts on the row that quits; Enter only goes out once it shows
// on the other one.
func TestStartupKeyFollowsTheCursor(t *testing.T) {
	const head = "Accessing workspace:\n /tmp/x\n Quick safety check: Is this a project you created or one you trust?\n\n"
	a := &Adapter{}
	for _, c := range []struct {
		popup, screen, want string
		ours                bool
	}{
		{"trust folder", head + " ❯ No, exit\n   Yes, I trust this folder\n\n Enter to confirm", "Down", true},
		{"trust folder", head + "   No, exit\n ❯ Yes, I trust this folder\n\n Enter to confirm", "Enter", true},
		{"trust folder", head + " ❯ 1. Yes, I trust this folder\n   2. No, exit", "Enter", true},
		{"trust folder", head, "", true},
		{"approval", " ❯ 1. Yes", "", false},
		{"", "❯ ", "", false},
	} {
		if got, ours := a.StartupKey(c.popup, c.screen); got != c.want || ours != c.ours {
			t.Errorf("%q on\n%s\n= %q %v, want %q %v", c.popup, c.screen, got, ours, c.want, c.ours)
		}
	}
}
