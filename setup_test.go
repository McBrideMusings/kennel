package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKennelOwn(t *testing.T) {
	for cmd, want := range map[string]bool{
		"'/Users/p/go/bin/kennel' vault hook": true,
		"$HOME/go/bin/kennel vault sync":      true,
		"kennel vault hook":                   true,
		"kennel hook vault":                   true,
		"'/bin/kennel' hook context":          true,
		"kennel hook vault && rm -rf ~":       false,
		"'/bin/kennel' hook codex -- /bin/sh -c ''\\''/bin/kennel'\\'' vault hook'": true,
		"/bin/kennel hook codex -- /bin/sh -c 'bash ~/.claude/hooks/guard.sh'":      false,
		"git commit -m 'ran kennel vault sync'":                                     false,
		"kennel-notify vault sync":                                                  false,
		"echo kennel vault hook":                                                    false,
		"kennel vault hook && rm -rf ~":                                             false,
		"kennel vault ls":                                                           false,
	} {
		if got := kennelOwn(cmd); got != want {
			t.Errorf("kennelOwn(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// settings.json is the user's hand-edited file: setup touches only its own
// handlers, keeps every other key, event, group and handler where it was,
// and a second pass returns the bytes unchanged.
func TestClaudeSettingsJSONKeepsTheRest(t *testing.T) {
	cur := []byte(`{
  "model": "opus",
  "hooks": {
    "Stop": [{"hooks": [{"type": "command", "command": "git commit -m 'ran kennel vault sync'"}]}],
    "PostToolUse": [
      {"matcher": "Edit|Write|MultiEdit", "hooks": [
        {"type": "command", "command": "$HOME/go/bin/kennel vault hook", "timeout": 30},
        {"type": "command", "command": "bash ~/.claude/hooks/fmt.sh"}
      ]}
    ],
    "SessionStart": [{"hooks": [{"type": "command", "command": "kennel vault sync"}]}]
  },
  "permissions": {"allow": ["Bash(ls:*)"]}
}
`)
	out, err := claudeSettingsJSON(cur, "/bin/kennel", false, false)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := objectKeys(out, "")
	if strings.Join(keys, ",") != "model,hooks,permissions" {
		t.Fatalf("top keys %v", keys)
	}
	events, _ := objectKeys(out, "hooks")
	if strings.Join(events, ",") != "Stop,PostToolUse" {
		t.Fatalf("events %v; SessionStart must go when no home is set\n%s", events, out)
	}
	var s claudeSettings
	json.Unmarshal(out, &s)
	if c := s.Hooks["Stop"][0].Hooks[0].Command; c != "git commit -m 'ran kennel vault sync'" {
		t.Fatalf("user's Stop handler changed: %q", c)
	}
	post := s.Hooks["PostToolUse"]
	if len(post) != 2 || len(post[0].Hooks) != 1 || post[0].Hooks[0].Command != "bash ~/.claude/hooks/fmt.sh" ||
		post[1].Hooks[0].Command != "'/bin/kennel' hook vault" || post[1].Matcher != "Edit|Write|MultiEdit" {
		t.Fatalf("PostToolUse groups wrong:\n%s", out)
	}
	if again, _ := claudeSettingsJSON(out, "/bin/kennel", false, false); string(again) != string(out) {
		t.Fatalf("second pass changed the file:\n%s", again)
	}
	synced, _ := claudeSettingsJSON(out, "/bin/kennel", true, false)
	if json.Unmarshal(synced, &s); len(s.Hooks["SessionStart"]) != 1 || s.Hooks["SessionStart"][0].Hooks[0].Command != "'/bin/kennel' vault sync" {
		t.Fatalf("home set but no sync hook:\n%s", synced)
	}
	if _, err := claudeSettingsJSON([]byte(`{"hooks":`), "/bin/kennel", false, false); err == nil {
		t.Fatal("malformed settings.json accepted")
	}
}

// Setup never creates a Claude home, and never overwrites a SKILL.md it did
// not write.
func TestSetupLeavesWhatIsNotItsOwn(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("KENNEL_CONFIG_DIR", filepath.Join(h, ".cfg"))
	t.Setenv("PI_CODING_AGENT_DIR", "")
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), nil, 0o644)
	mine := filepath.Join(h, ".codex", "skills", "kennel", "SKILL.md")
	os.MkdirAll(filepath.Dir(mine), 0o755)
	os.WriteFile(mine, []byte("my own notes\n"), 0o644)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, code := quiet(t, func() int { return cmdSetup(cfg, []string{"apply"}) }); code != 1 {
		t.Fatalf("apply over a foreign skill exited %d, want 1", code)
	}
	if _, err := os.Stat(filepath.Join(h, ".claude")); !os.IsNotExist(err) {
		t.Fatal("setup created ~/.claude on a machine without it")
	}
	if b, _ := os.ReadFile(mine); string(b) != "my own notes\n" {
		t.Fatalf("foreign SKILL.md overwritten: %q", b)
	}
	os.WriteFile(mine, kennelSkill[:len(kennelSkill)/2], 0o644)
	quiet(t, func() int { return cmdSetup(cfg, []string{"apply"}) })
	if b, _ := os.ReadFile(mine); string(b) != string(kennelSkill) {
		t.Fatal("setup did not refresh its own older SKILL.md")
	}
}
