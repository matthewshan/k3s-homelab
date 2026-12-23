package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

const maxCommandLen = 1000

// blockedCommands would break live backups (save hold/resume/query are how
// Bedrockifier copies the world), stop the server, or move players or the
// server elsewhere. Checked as the command name and after every "run" so
// `execute ... run save resume` is caught too.
var blockedCommands = map[string]string{
	"save":                    "save hold/query/resume would interfere with live backups",
	"stop":                    "stopping the server is done through Kubernetes, not this page",
	"reloadconfig":            "reloads server configuration files",
	"reloadpacketlimitconfig": "reloads server configuration files",
	"transfer":                "sends players to another server",
	"wsserver":                "connects the server to a websocket server",
	"connect":                 "connects the server to a websocket server",
}

// normalizeCommand trims a command, removes a leading slash and rejects
// anything that could smuggle a second console line or terminal escape.
func normalizeCommand(raw string) (string, error) {
	cmd := strings.TrimSpace(raw)
	cmd = strings.TrimPrefix(cmd, "/")
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return "", errors.New("empty command")
	}
	if len(cmd) > maxCommandLen {
		return "", fmt.Errorf("command is longer than %d characters", maxCommandLen)
	}
	for _, r := range cmd {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return "", errors.New("command contains control characters")
		}
	}
	return cmd, nil
}

// checkBlocked returns a reason if the command must not run.
func checkBlocked(cmd string) string {
	fields := strings.Fields(strings.ToLower(cmd))
	for i, f := range fields {
		if i == 0 || fields[i-1] == "run" {
			name := strings.TrimPrefix(f, "/")
			if reason, ok := blockedCommands[name]; ok {
				return fmt.Sprintf("/%s is blocked: %s", name, reason)
			}
		}
	}
	return ""
}

func isAllowlistChange(cmd string) bool {
	f := strings.Fields(strings.ToLower(cmd))
	if len(f) < 2 {
		return false
	}
	if f[0] != "allowlist" && f[0] != "whitelist" {
		return false
	}
	return f[1] == "add" || f[1] == "remove"
}
