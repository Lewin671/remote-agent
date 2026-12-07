package procgroup

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// CheckExited verifies that every recorded process group ID in pgidFile has no
// surviving non-zombie processes. Each recorded ID must belong to a child
// started with Setpgid: true (so $$ is its process group leader). If any live
// process remains, CheckExited defensively SIGKILLs the recorded process groups
// and returns the matching ps lines.
func CheckExited(pgidFile string) ([]string, error) {
	b, err := os.ReadFile(pgidFile)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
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
		return nil, nil
	}
	out, err := exec.Command("ps", "-axo", "pgid=,pid=,stat=,comm=").Output()
	if err != nil {
		return nil, err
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
	}
	return alive, nil
}
