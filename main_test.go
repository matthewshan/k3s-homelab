package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeCommand(t *testing.T) {
	ok := map[string]string{
		"/list":          "list",
		"  say hi  ":     "say hi",
		"/ give @a dirt": "give @a dirt",
	}
	for in, want := range ok {
		got, err := normalizeCommand(in)
		if err != nil || got != want {
			t.Errorf("normalizeCommand(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "/", "say hi\nstop", "say hi\rstop", "say \x1b[2J", "say \u2028stop", strings.Repeat("a", maxCommandLen+1)} {
		if _, err := normalizeCommand(bad); err == nil {
			t.Errorf("normalizeCommand(%q) accepted", bad)
		}
	}
}

func TestCheckBlocked(t *testing.T) {
	blocked := []string{"save hold", "SAVE resume", "stop", "execute as @a run save query", "execute as @a at @s run /stop", "transfer @a host 1", "connect ws://x", "wsserver ws://x", "reloadconfig"}
	for _, c := range blocked {
		if checkBlocked(c) == "" {
			t.Errorf("%q not blocked", c)
		}
	}
	allowed := []string{"list", "say stop", "give @a stone", "tell Steve save hold", "execute as @a run say saved", "allowlist add x"}
	for _, c := range allowed {
		if r := checkBlocked(c); r != "" {
			t.Errorf("%q blocked: %s", c, r)
		}
	}
}

func TestParsePlayers(t *testing.T) {
	p := parsePlayers([]string{"[2026-12-23 03:57:58:446 INFO] There are 2/10 players online:", "Steve, Big Alex"})
	if p == nil || p.Online != 2 || p.Max != 10 || len(p.Players) != 2 || p.Players[1] != "Big Alex" {
		t.Fatalf("got %+v", p)
	}
	p = parsePlayers([]string{"There are 0/10 players online:"})
	if p == nil || p.Online != 0 || len(p.Players) != 0 {
		t.Fatalf("got %+v", p)
	}
	if parsePlayers([]string{"something else"}) != nil {
		t.Fatal("expected nil")
	}
}

func TestConsolePassword(t *testing.T) {
	dir := t.TempDir()
	yaml := filepath.Join(dir, ".remote-console.yaml")
	os.WriteFile(yaml, []byte("password: \"abc123\"\n"), 0o600)
	s := ServerConfig{PasswordFile: yaml}
	if p, err := s.consolePassword(); err != nil || p != "abc123" {
		t.Fatalf("yaml: %q %v", p, err)
	}
	plain := filepath.Join(dir, "pw")
	os.WriteFile(plain, []byte("secret\n"), 0o600)
	s = ServerConfig{PasswordFile: plain}
	if p, err := s.consolePassword(); err != nil || p != "secret" {
		t.Fatalf("plain: %q %v", p, err)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	os.WriteFile(path, []byte(`{"servers":[{"id":"main","console":"mc:2222","passwordEnv":"PW"}]}`), 0o600)
	cfg, err := loadConfig(path)
	if err != nil || cfg.Servers[0].Edition != "bedrock" || cfg.Servers[0].Name != "main" {
		t.Fatalf("%+v %v", cfg, err)
	}
	os.WriteFile(path, []byte(`{"servers":[{"id":"main","console":"mc:2222"}]}`), 0o600)
	if _, err := loadConfig(path); err == nil {
		t.Fatal("expected error without password source")
	}
	os.WriteFile(path, []byte(`{"servers":[{"id":"Bad Id","console":"mc:2222","passwordEnv":"PW"}]}`), 0o600)
	if _, err := loadConfig(path); err == nil {
		t.Fatal("expected error for bad id")
	}
}

func TestConvertMojang(t *testing.T) {
	raw := []byte(`{"command_enums":[{"name":"Item","values":[{"value":"minecraft:dirt"},{"value":"dirt"},{"value":"custom"}]},{"name":"Unused","values":[{"value":"x"}]}],
	"commands":[{"name":"give","description":"d","aliases":[],"overloads":[{"params":[{"name":"player","is_optional":false,"type":{"name":"SELECTION"}},{"name":"item","is_optional":false,"type":{"name":"ITEM"}}]}]}]}`)
	c, err := convertMojang(raw, "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Enums["ITEM"]; len(got) != 2 || got[0] != "minecraft:dirt" || got[1] != "custom" {
		t.Fatalf("ITEM = %v", got)
	}
	if _, ok := c.Enums["UNUSED"]; ok {
		t.Fatal("unused enum kept")
	}
	m := withExtras(c, map[string][]string{"ITEM": {"fd:tomato"}})
	if len(m.Enums["ITEM"]) != 3 || len(c.Enums["ITEM"]) != 2 {
		t.Fatal("withExtras must copy")
	}
}

func TestStripJSONComments(t *testing.T) {
	in := []byte("{\n // c\n \"a\": \"http://x\", /* b */ \"b\": 1}")
	got := string(stripJSONComments(in))
	if !strings.Contains(got, `"http://x"`) || strings.Contains(got, "// c") || strings.Contains(got, "/* b */") {
		t.Fatalf("got %q", got)
	}
}
