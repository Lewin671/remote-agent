package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/Lewin671/remote-agent/internal/daemon"
	"github.com/Lewin671/remote-agent/internal/ptyhost"
)

func runPTYHost(args []string) int {
	fs := flag.NewFlagSet("pty-host", flag.ContinueOnError)
	sock := fs.String("socket", "", "control socket path")
	launchFile := fs.String("launch-file", "", "JSON file with argv, env, and clean_env for the command; deleted once read")
	envFile := fs.String("env-file", "", "JSON file with environment variables for the command; deleted once read")
	cleanEnv := fs.Bool("clean-env", false, "give the command only the environment in --env-file, not this process's")
	if err := fs.Parse(args); err != nil || *sock == "" {
		fmt.Fprintln(os.Stderr, "usage: remote-agent pty-host --socket PATH (--launch-file PATH | [--env-file PATH] [--clean-env] -- command [args])")
		return 2
	}
	var (
		childArgv []string
		vars      map[string]string
		hasVars   bool
		clean     bool
	)
	if *launchFile != "" {
		if *envFile != "" || *cleanEnv || fs.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "usage: remote-agent pty-host --socket PATH (--launch-file PATH | [--env-file PATH] [--clean-env] -- command [args])")
			return 2
		}
		spec, err := ptyhost.LoadLaunchSpec(*launchFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "remote-agent pty-host:", err)
			time.Sleep(3 * time.Second)
			return 1
		}
		childArgv = spec.Argv
		vars = spec.Env
		hasVars = spec.Env != nil || spec.CleanEnv
		clean = spec.CleanEnv
	} else {
		if fs.NArg() == 0 || (*cleanEnv && *envFile == "") {
			fmt.Fprintln(os.Stderr, "usage: remote-agent pty-host --socket PATH (--launch-file PATH | [--env-file PATH] [--clean-env] -- command [args])")
			return 2
		}
		childArgv = fs.Args()
		clean = *cleanEnv
		if *envFile != "" {
			loaded, err := loadEnvFile(*envFile)
			if err != nil {
				fmt.Fprintln(os.Stderr, "remote-agent pty-host:", err)
				time.Sleep(3 * time.Second)
				return 1
			}
			vars = loaded
			hasVars = true
		}
	}
	var env []string
	if hasVars {
		if clean {
			// The command starts with exactly these variables. A login
			// shell must not inherit this process's environment: it is
			// the daemon's copy, which may hold an outdated PATH.
			if vars == nil {
				vars = map[string]string{}
			}
			env = envList(vars)
		} else {
			daemon.ScrubParentAgentEnv()
			for k, v := range vars {
				if err := os.Setenv(k, v); err != nil {
					fmt.Fprintln(os.Stderr, "remote-agent pty-host:", err)
					time.Sleep(3 * time.Second)
					return 1
				}
			}
		}
	}
	code, err := ptyhost.Run(*sock, childArgv, env)
	if err != nil {
		fmt.Fprintln(os.Stderr, "remote-agent pty-host:", err)
		// Keep the message visible if the pane is about to close.
		time.Sleep(3 * time.Second)
	}
	return code
}

// envList renders an environment file's variables as the list exec takes.
// The pane's TERM is kept unless the file sets it: the terminal a login
// shell starts in is this pane, whatever tmux calls it.
func envList(vars map[string]string) []string {
	if _, ok := vars["TERM"]; !ok {
		if term := os.Getenv("TERM"); term != "" {
			vars["TERM"] = term
		}
	}
	env := make([]string, 0, len(vars))
	for k, v := range vars {
		env = append(env, k+"="+v)
	}
	return env
}

// loadEnvFile reads the variables in a JSON file and deletes the file.
func loadEnvFile(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	os.Remove(path)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return env, nil
}
