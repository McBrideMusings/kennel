package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readConfigFile(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(configPath())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func profileRun(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return quiet(t, func() int { return cmdProfile(cfg, args) })
}

// profile lists each profile with each tool's folder, the base folder when the
// profile names none, and --json gives absolute folders for scripts.
func TestProfileList(t *testing.T) {
	h, _, err := shareSandbox(t, "[tools.codex]\nbase = \"~/.codex\"\nshared = []\n[profiles.personal]\n[profiles.work]\nclaude = \"~/.claude-work\"\n")
	if err != nil {
		t.Fatal(err)
	}
	out, code := profileRun(t)
	if code != 0 || !strings.Contains(out, "personal  claude ~/.claude       codex ~/.codex") || !strings.Contains(out, "work      claude ~/.claude-work  codex ~/.codex") {
		t.Fatalf("profile list exit %d:\n%s", code, out)
	}
	out, _ = profileRun(t, "--json")
	if !strings.Contains(out, `"claude": "`+filepath.Join(h, ".claude-work")+`"`) {
		t.Errorf("profile --json:\n%s", out)
	}
}

// add writes a new table, set changes one folder in place keeping the file's
// other lines, rm deletes the table, and each refuses what would break the
// config: a duplicate, a base folder, a tool with no block, a route naming it.
func TestProfileAddSetRm(t *testing.T) {
	_, _, err := shareSandbox(t, "# my config\n[tools.codex]\nbase = \"~/.codex\"\nshared = []\n\n[profiles.personal]\n\n[profiles.work]\nclaude = \"~/.claude-work\" # work login\n\n[copied]\n")
	if err != nil {
		t.Fatal(err)
	}
	if out, code := profileRun(t, "add", "client", "claude=~/.claude-client", "codex=~/.codex-client"); code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	got := readConfigFile(t)
	if !strings.Contains(got, "[profiles.client]\nclaude = \"~/.claude-client\"\ncodex = \"~/.codex-client\"\n") || !strings.Contains(got, "# my config\n[tools.codex]") {
		t.Fatalf("config after add:\n%s", got)
	}
	if _, err := loadConfig(); err != nil {
		t.Fatalf("config after add does not load: %v", err)
	}
	if out, code := profileRun(t, "set", "work", "claude", "~/.claude-w2"); code != 0 {
		t.Fatalf("set exit %d: %s", code, out)
	}
	if got := readConfigFile(t); !strings.Contains(got, "claude = \"~/.claude-w2\" # work login\n") {
		t.Fatalf("set lost the comment or moved the line:\n%s", got)
	}
	for _, args := range [][]string{
		{"add", "work", "claude=~/x"}, {"add", "bad name", "claude=~/x"}, {"add", "n", "claude=~/.claude"},
		{"add", "n", "nope=~/x"}, {"add", "n", "claude"}, {"set", "ghost", "claude", "~/x"}, {"rm", "ghost"}, {"zap"},
	} {
		if out, code := profileRun(t, args...); code == 0 {
			t.Errorf("profile %v succeeded:\n%s", args, out)
		}
	}
	os.WriteFile(routesPath(), []byte("~/p client\n"), 0o644)
	if _, code := profileRun(t, "rm", "client"); code == 0 {
		t.Error("rm deleted a profile a route names")
	}
	os.WriteFile(routesPath(), nil, 0o644)
	if out, code := profileRun(t, "rm", "client"); code != 0 {
		t.Fatalf("rm exit %d: %s", code, out)
	}
	got = readConfigFile(t)
	if strings.Contains(got, "client") || !strings.Contains(got, "[profiles.work]\nclaude = \"~/.claude-w2\" # work login\n\n[copied]") {
		t.Fatalf("config after rm:\n%s", got)
	}
}

// status is one screen: the route, the vault line and doctor's count.
func TestStatusScreen(t *testing.T) {
	_, cfg, err := shareSandbox(t, "[profiles.personal]\n")
	if err != nil {
		t.Fatal(err)
	}
	out, code := quiet(t, func() int { return cmdStatus(cfg, nil) })
	if code != 0 || !strings.Contains(out, "profile\t") || !strings.Contains(out, "vault\t") || !strings.Contains(out, "doctor\t") {
		t.Fatalf("status exit %d:\n%s", code, out)
	}
	if _, code := quiet(t, func() int { return cmdStatus(cfg, []string{"x"}) }); code == 0 {
		t.Error("status accepted an argument")
	}
}
