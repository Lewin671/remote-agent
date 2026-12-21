package screens

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

var agyBasePromptSlashCommands = []string{
	"/plan",
	"/boost",
	"/goal",
	"/teamwork",
	"/grill-me",
	"/learn",
}

// MachineSupportsAgySwarm reports whether machine advertises Antigravity /swarm support.
func MachineSupportsAgySwarm(m *lists.Machine) bool {
	return m != nil && m.Meta != nil && m.Meta.GetCapabilities().GetAgySwarm()
}

// IsSwarmPrompt reports whether raw starts with /swarm (excluding TUI-only "/swarm board").
func IsSwarmPrompt(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "/swarm" {
		return true
	}
	if !strings.HasPrefix(trimmed, "/swarm") || len(trimmed) == len("/swarm") {
		return false
	}
	next := trimmed[len("/swarm")]
	if next != ' ' && next != '\t' && next != '\n' && next != '\r' {
		return false
	}
	rest := strings.TrimSpace(trimmed[len("/swarm"):])
	if rest == "board" {
		return false
	}
	if strings.HasPrefix(rest, "board") && len(rest) > len("board") {
		c := rest[len("board")]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			return false
		}
	}
	return true
}

// FormatSwarmPrompt prepends "/swarm " to raw unless raw already starts with /swarm.
func FormatSwarmPrompt(raw string) string {
	trimmedLead := strings.TrimLeft(raw, " \t\r\n")
	if trimmedLead == "/swarm" {
		return trimmedLead
	}
	if strings.HasPrefix(trimmedLead, "/swarm") && len(trimmedLead) > len("/swarm") {
		c := trimmedLead[len("/swarm")]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			return trimmedLead
		}
	}
	if trimmedLead == "" {
		return "/swarm"
	}
	return "/swarm " + trimmedLead
}

// PromptSlashCommandsFor returns the slash commands that act as model prompts
// (rather than TUI-only commands) for agent in the chat composer.
func PromptSlashCommandsFor(agent v1.Agent, supportsSwarm bool) []string {
	if lists.EffectiveAgent(agent) != v1.Agent_AGENT_ANTIGRAVITY {
		return nil
	}
	out := make([]string, 0, len(agyBasePromptSlashCommands)+1)
	if supportsSwarm {
		out = append(out, "/swarm")
	}
	out = append(out, agyBasePromptSlashCommands...)
	return out
}

// NeedsSlashWarning reports whether raw starts with "/" and is NOT a recognized
// prompt-bearing slash command in allowed.
func NeedsSlashWarning(raw string, allowed []string) bool {
	t := strings.TrimSpace(raw)
	if !strings.HasPrefix(t, "/") {
		return false
	}
	if len(allowed) == 0 {
		return true
	}
	cmd := t
	rest := ""
	if idx := strings.IndexAny(t, " \t\r\n"); idx >= 0 {
		cmd = t[:idx]
		rest = strings.TrimSpace(t[idx:])
	}
	if !slices.Contains(allowed, cmd) {
		return true
	}
	switch cmd {
	case "/plan":
		return rest == ""
	case "/swarm":
		if rest == "board" {
			return true
		}
		if strings.HasPrefix(rest, "board") && len(rest) > len("board") {
			c := rest[len("board")]
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				return true
			}
		}
		return false
	default:
		return false
	}
}
