package ptyhost

import (
	"encoding/json"
	"fmt"
	"os"
)

// LaunchSpec describes the child process started by pty-host, serialized into
// a 0600 file that pty-host reads and deletes immediately so neither
// environment secrets nor untrusted child argv pass through tmux's CLI.
type LaunchSpec struct {
	Argv     []string          `json:"argv"`
	Env      map[string]string `json:"env,omitempty"`
	CleanEnv bool              `json:"clean_env,omitempty"`
}

// LoadLaunchSpec reads a LaunchSpec JSON file and deletes it immediately.
func LoadLaunchSpec(path string) (LaunchSpec, error) {
	b, err := os.ReadFile(path)
	_ = os.Remove(path)
	if err != nil {
		return LaunchSpec{}, err
	}
	var spec LaunchSpec
	if err := json.Unmarshal(b, &spec); err != nil {
		return LaunchSpec{}, fmt.Errorf("%s: %w", path, err)
	}
	if len(spec.Argv) == 0 {
		return LaunchSpec{}, fmt.Errorf("%s: empty argv", path)
	}
	return spec, nil
}
