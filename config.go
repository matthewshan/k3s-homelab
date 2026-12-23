package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// ServerConfig describes one Minecraft server reachable through itzg's
// mc-server-runner SSH remote console (ENABLE_SSH / --remote-console).
type ServerConfig struct {
	// ID is used in URLs. Lowercase letters, digits and dashes.
	ID string `json:"id"`
	// Name is shown in the server picker.
	Name string `json:"name"`
	// Edition selects the autocomplete catalog. Only "bedrock" for now.
	Edition string `json:"edition"`
	// Console is host:port of the SSH remote console.
	Console string `json:"console"`
	// PasswordEnv names an environment variable holding the console password
	// (itzg's RCON_PASSWORD). PasswordFile is the alternative; it may be
	// itzg's .remote-console.yaml or a file holding just the password. Both
	// are re-read on every reconnect, so a rotated password is picked up.
	PasswordEnv  string `json:"passwordEnv,omitempty"`
	PasswordFile string `json:"passwordFile,omitempty"`
	// ExtraIDsFile optionally lists add-on identifiers for autocomplete, one
	// per line as "item <id>" or "block <id>" (see `minecraft-console pack-ids`).
	ExtraIDsFile string `json:"extraIdsFile,omitempty"`
	// AllowlistFromEnv means the allow-list is rewritten from configuration
	// on every server start (itzg ALLOW_LIST_USERS), so console changes to it
	// are temporary. The page shows a reminder after allowlist add/remove.
	AllowlistFromEnv bool `json:"allowlistFromEnv,omitempty"`
}

type Config struct {
	Servers []ServerConfig `json:"servers"`
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

func loadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(cfg.Servers) == 0 {
		return nil, errors.New("no servers configured")
	}
	seen := map[string]bool{}
	for i := range cfg.Servers {
		s := &cfg.Servers[i]
		if !idPattern.MatchString(s.ID) {
			return nil, fmt.Errorf("server %d: invalid id %q", i, s.ID)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("duplicate server id %q", s.ID)
		}
		seen[s.ID] = true
		if s.Name == "" {
			s.Name = s.ID
		}
		if s.Edition == "" {
			s.Edition = "bedrock"
		}
		if s.Edition != "bedrock" {
			return nil, fmt.Errorf("server %s: edition %q not supported yet", s.ID, s.Edition)
		}
		if s.Console == "" {
			return nil, fmt.Errorf("server %s: console address is required", s.ID)
		}
		if (s.PasswordEnv == "") == (s.PasswordFile == "") {
			return nil, fmt.Errorf("server %s: set exactly one of passwordEnv, passwordFile", s.ID)
		}
	}
	return &cfg, nil
}

var yamlPassword = regexp.MustCompile(`(?m)^\s*password\s*[:=]\s*"?([^"\r\n]*)"?\s*$`)

// consolePassword reads the current password. Called on every connect.
func (s *ServerConfig) consolePassword() (string, error) {
	if s.PasswordEnv != "" {
		p := os.Getenv(s.PasswordEnv)
		if p == "" {
			return "", fmt.Errorf("environment variable %s is empty", s.PasswordEnv)
		}
		return p, nil
	}
	raw, err := os.ReadFile(s.PasswordFile)
	if err != nil {
		return "", err
	}
	if m := yamlPassword.FindSubmatch(raw); m != nil {
		return string(m[1]), nil
	}
	p := strings.TrimSpace(string(raw))
	if p == "" {
		return "", fmt.Errorf("%s is empty", s.PasswordFile)
	}
	return p, nil
}
