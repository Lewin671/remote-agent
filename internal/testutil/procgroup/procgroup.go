package procgroup

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// AssertExited verifies that every recorded process group ID in pgidFile has no
// surviving non-zombie processes. Each recorded ID must belong to a child
// started with Setpgid: true (so $$ is its process group leader). If any live
// process remains, AssertExited defensively SIGKILLs the recorded process groups
// before failing the test.
func AssertExited(t testing.TB, pgidFile string) {
	t.Helper()
	b, err := os.ReadFile(pgidFile)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatalf("read recorded pgids: %v", err)
	}
	seen := map[int]bool{}
	var pgids []int
	for _, line := range strings.Fields(string(b)) {
		pgid, err := strconv.Atoi(line)
		if err != nil || pgid <= 0 || seen[pgid] {
			continue
		}
		seen[pgid] = true
		pgids = append(pgids, pgid)
	}
	if len(pgids) == 0 {
		return
	}
	out, err := exec.Command("ps", "-axo", "pgid=,pid=,stat=,comm=").Output()
	if err != nil {
		t.Fatalf("ps failed while checking probe process groups: %v", err)
	}
	var alive []string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pgid, err := strconv.Atoi(fields[0])
		if err != nil || !seen[pgid] {
			continue
		}
		if strings.HasPrefix(fields[2], "Z") {
			continue
		}
		alive = append(alive, strings.TrimSpace(line))
	}
	if len(alive) > 0 {
		for _, pgid := range pgids {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		t.Errorf("probe left surviving child processes: %s", strings.Join(alive, "; "))
	}
}
