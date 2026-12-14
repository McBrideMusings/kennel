package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// installWorld is the vault sandbox with the skill "recomp" in the vault and a
// work profile whose Claude home is its own folder.
func installWorld(t *testing.T, extra string) (home, item string) {
	t.Helper()
	h, item := vaultWithSkill(t)
	cfg := vaultConfig + extra
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(cfg), 0o644)
	os.MkdirAll(filepath.Join(h, ".claude-work"), 0o755)
	// vault add linked the original; this test starts from nothing installed.
	os.Remove(filepath.Join(h, ".claude", "skills", "recomp"))
	return h, item
}

func linkAt(t *testing.T, p, want string) bool {
	t.Helper()
	got, err := os.Readlink(p)
	return err == nil && got == want
}

// vault install with no flag fills only personal; --profile moves the item to
// that profile; --tool fills every profile of the tool; the record follows.
func TestInstallProfileAndTool(t *testing.T) {
	h, item := installWorld(t, "")
	personal := filepath.Join(h, ".claude", "skills", "recomp")
	work := filepath.Join(h, ".claude-work", "skills", "recomp")
	cfgText := func() string { b, _ := os.ReadFile(filepath.Join(h, ".cfg", "config.toml")); return string(b) }

	if out, code := vaultRun(t, "install", "recomp", "claude"); code != 0 {
		t.Fatalf("install exited %d: %s", code, out)
	}
	if !linkAt(t, personal, item) || linkAt(t, work, item) || !strings.Contains(cfgText(), `"skills/recomp" = "claude/personal"`) {
		t.Fatalf("default install: personal %v work %v\n%s", linkAt(t, personal, item), linkAt(t, work, item), cfgText())
	}
	if out, code := vaultRun(t, "install", "recomp", "claude", "--profile", "work"); code != 0 {
		t.Fatalf("install --profile exited %d: %s", code, out)
	}
	if linkAt(t, personal, item) || !linkAt(t, work, item) || !strings.Contains(cfgText(), `"skills/recomp" = "claude/work"`) {
		t.Fatalf("--profile work: personal %v work %v\n%s", linkAt(t, personal, item), linkAt(t, work, item), cfgText())
	}
	if _, code := vaultRun(t, "install", "recomp", "claude", "--tool"); code != 0 {
		t.Fatal("install --tool failed")
	}
	if !linkAt(t, personal, item) || !linkAt(t, work, item) || !strings.Contains(cfgText(), `"skills/recomp" = "claude"`) {
		t.Fatalf("--tool: personal %v work %v", linkAt(t, personal, item), linkAt(t, work, item))
	}
	if _, code := vaultRun(t, "install", "recomp", "claude", "--profile", "nope"); code != 1 {
		t.Fatal("an unknown profile did not exit 1")
	}
	if _, code := vaultRun(t, "install", "recomp", "claude", "--tool", "--profile", "work"); code != 1 {
		t.Fatal("--tool with --profile did not exit 1")
	}
}

// A profile added after a --tool install gets the item from doctor --fix.
func TestInstallToolReachesLaterProfile(t *testing.T) {
	h, item := installWorld(t, "")
	vaultRun(t, "install", "recomp", "claude", "--tool")
	f, _ := os.OpenFile(filepath.Join(h, ".cfg", "config.toml"), os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString("[profiles.lab]\nclaude = \"~/.claude-lab\"\n")
	f.Close()
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	quiet(t, func() int { doctorFix(cfg); return 0 })
	if !linkAt(t, filepath.Join(h, ".claude-lab", "skills", "recomp"), item) {
		t.Fatal("doctor --fix did not link the item into the new profile")
	}
}

// A profile that no longer shares skills turns its link into a folder of its own
// under doctor --fix, and the vault links in it go into the record.
func TestDoctorFixMakesProfileFoldersReal(t *testing.T) {
	h, item := installWorld(t, "")
	base := filepath.Join(h, ".claude")
	os.MkdirAll(filepath.Join(base, "skills"), 0o755)
	os.Symlink(item, filepath.Join(base, "skills", "recomp"))
	os.WriteFile(filepath.Join(base, "CLAUDE.md"), []byte("rules\n"), 0o644)
	work := filepath.Join(h, ".claude-work")
	os.Symlink(filepath.Join(base, "skills"), filepath.Join(work, "skills"))
	os.Symlink(filepath.Join(base, "CLAUDE.md"), filepath.Join(work, "CLAUDE.md"))
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	quiet(t, func() int { doctorFix(cfg); return 0 })
	if fi, _ := os.Lstat(filepath.Join(work, "skills")); fi == nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		t.Fatal("work's skills is still a link")
	}
	if !linkAt(t, filepath.Join(work, "skills", "recomp"), item) {
		t.Fatal("the vault link did not come along into work's own skills folder")
	}
	if b, _ := os.ReadFile(filepath.Join(work, "CLAUDE.md")); string(b) != "rules\n" {
		t.Fatalf("work's CLAUDE.md = %q", b)
	}
	if fi, _ := os.Lstat(filepath.Join(work, "CLAUDE.md")); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("work's CLAUDE.md is still a link")
	}
	if b, _ := os.ReadFile(filepath.Join(h, ".cfg", "config.toml")); !strings.Contains(string(b), `"skills/recomp" = "claude/personal claude/work"`) {
		t.Fatalf("record not written:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(base, "skills", "recomp")); err != nil {
		t.Fatal("the base lost its item")
	}
	// A narrowed record does not link a pruned item back, and unlink refuses
	// a recorded link.
	if _, code := vaultRun(t, "unlink", filepath.Join(work, "skills", "recomp")); code != 1 {
		t.Fatal("unlink of a recorded link did not exit 1")
	}
}

// install --event registers the hook in each target's settings.json and a move
// takes the entry out of the old home; other entries stay.
func TestInstallHookRegistersEvent(t *testing.T) {
	h, _ := installWorld(t, "")
	hook := filepath.Join(h, "src", "guard.sh")
	os.WriteFile(hook, []byte("#!/bin/sh\n# kennel-hook: claude-only\n"), 0o755)
	if out, code := vaultRun(t, "add", hook, "--kind", "hook"); code != 0 {
		t.Fatalf("add exited %d: %s", code, out)
	}
	os.Remove(filepath.Join(h, ".claude", "hooks", "guard.sh"))
	os.WriteFile(filepath.Join(h, ".claude-work", "settings.json"), []byte(`{"model":"x","hooks":{"PreToolUse":[{"matcher":"Read","hooks":[{"type":"command","command":"keep.sh"}]}]}}`), 0o644)
	if out, code := vaultRun(t, "install", "hooks/guard.sh", "claude", "--profile", "work", "--event", "PreToolUse", "--matcher", "Bash"); code != 0 {
		t.Fatalf("install exited %d: %s", code, out)
	}
	b, _ := os.ReadFile(filepath.Join(h, ".claude-work", "settings.json"))
	for _, want := range []string{`"keep.sh"`, filepath.Join(h, ".claude-work", "hooks", "guard.sh"), `"matcher": "Bash"`, `"model": "x"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("settings.json lacks %q:\n%s", want, b)
		}
	}
	if _, code := vaultRun(t, "install", "hooks/guard.sh", "claude", "--event", "PreToolUse", "--matcher", "Bash"); code != 0 {
		t.Fatal("install to personal failed")
	}
	b, _ = os.ReadFile(filepath.Join(h, ".claude-work", "settings.json"))
	if strings.Contains(string(b), "guard.sh") || !strings.Contains(string(b), `"keep.sh"`) {
		t.Errorf("the move left work's settings.json as:\n%s", b)
	}
	if p, _ := os.ReadFile(filepath.Join(h, ".claude", "settings.json")); !strings.Contains(string(p), "guard.sh") {
		t.Errorf("personal's settings.json lacks the entry:\n%s", p)
	}
}

// vault rm of a recorded item removes the record and the links kennel made,
// and leaves a link nobody recorded as a reason to refuse.
func TestVaultRmRecordedItem(t *testing.T) {
	h, _ := installWorld(t, "")
	vaultRun(t, "install", "recomp", "claude", "--tool")
	os.Remove(filepath.Join(h, "src", "recomp"))
	other := filepath.Join(h, "proj", ".claude", "skills", "recomp")
	os.MkdirAll(filepath.Join(h, "proj"), 0o755)
	vaultRun(t, "install", "recomp", "claude", "--project", filepath.Join(h, "proj"))
	if _, code := vaultRun(t, "rm", "recomp"); code != 1 {
		t.Fatal("rm with an unrecorded link did not exit 1")
	}
	if _, err := os.Lstat(filepath.Join(h, ".claude", "skills", "recomp")); err != nil {
		t.Fatal("a refused rm removed a recorded link")
	}
	os.Remove(other)
	if out, code := vaultRun(t, "rm", "recomp"); code != 0 {
		t.Fatalf("rm exited %d: %s", code, out)
	}
	b, _ := os.ReadFile(filepath.Join(h, ".cfg", "config.toml"))
	if strings.Contains(string(b), "[installed]") && strings.Contains(string(b), "skills/recomp") {
		t.Fatalf("record left behind:\n%s", b)
	}
	if _, err := os.Lstat(filepath.Join(h, ".claude-work", "skills", "recomp")); err == nil {
		t.Fatal("rm left work's link")
	}
}

// A hook's settings.json entry goes when the hook moves to another profile
// without --event, and a group this edit does not touch keeps its place.
func TestHookMoveUnregistersAndKeepsOtherGroups(t *testing.T) {
	h, _ := installWorld(t, "")
	hook := filepath.Join(h, "src", "guard.sh")
	os.WriteFile(hook, []byte("#!/bin/sh\n# kennel-hook: claude-only\n"), 0o755)
	vaultRun(t, "add", hook, "--kind", "hook")
	os.Remove(filepath.Join(h, ".claude", "hooks", "guard.sh"))
	os.MkdirAll(filepath.Join(h, ".claude"), 0o755)
	os.WriteFile(filepath.Join(h, ".claude", "settings.json"), []byte(`{"hooks":{"Stop":[{"matcher":"","hooks":[]}]}}`), 0o644)
	if out, code := vaultRun(t, "install", "hooks/guard.sh", "claude", "--event", "PreToolUse"); code != 0 {
		t.Fatalf("first install %d: %s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(h, ".claude", "settings.json")); !strings.Contains(string(b), `"Stop"`) || !strings.Contains(string(b), "guard.sh") {
		t.Fatalf("after the first install settings.json is:\n%s", b)
	}
	if _, code := vaultRun(t, "install", "hooks/guard.sh", "claude", "--profile", "work"); code != 0 {
		t.Fatal("move failed")
	}
	b, _ := os.ReadFile(filepath.Join(h, ".claude", "settings.json"))
	if strings.Contains(string(b), "guard.sh") || !strings.Contains(string(b), `"Stop"`) {
		t.Fatalf("after the move settings.json is:\n%s", b)
	}
}

// --event refuses a target whose settings.json links to another home's.
func TestInstallEventRefusesLinkedSettings(t *testing.T) {
	h, _ := installWorld(t, "")
	hook := filepath.Join(h, "src", "guard.sh")
	os.WriteFile(hook, []byte("#!/bin/sh\n# kennel-hook: claude-only\n"), 0o755)
	vaultRun(t, "add", hook, "--kind", "hook")
	os.MkdirAll(filepath.Join(h, ".claude"), 0o755)
	os.WriteFile(filepath.Join(h, ".claude", "settings.json"), []byte("{}"), 0o644)
	os.Symlink(filepath.Join(h, ".claude", "settings.json"), filepath.Join(h, ".claude-work", "settings.json"))
	if _, code := vaultRun(t, "install", "hooks/guard.sh", "claude", "--profile", "work", "--event", "Stop"); code != 1 {
		t.Fatal("install --event into a linked settings.json did not exit 1")
	}
	if b, _ := os.ReadFile(filepath.Join(h, ".claude", "settings.json")); strings.Contains(string(b), "guard") {
		t.Fatalf("the base settings.json was written:\n%s", b)
	}
}

// Materializing one profile's link records that profile, so another
// profile is not handed its skills.
func TestMaterializeRecordsOnlyThatProfile(t *testing.T) {
	h, item := installWorld(t, "\n[profiles.lab]\nclaude = \"~/.claude-lab\"\n")
	base := filepath.Join(h, ".claude")
	os.MkdirAll(filepath.Join(base, "skills"), 0o755)
	os.Symlink(item, filepath.Join(base, "skills", "recomp"))
	os.MkdirAll(filepath.Join(h, ".claude-lab", "skills"), 0o755)
	os.Symlink(filepath.Join(base, "skills"), filepath.Join(h, ".claude-work", "skills"))
	cfg, _ := loadConfig()
	quiet(t, func() int { doctorFix(cfg); return 0 })
	if _, err := os.Lstat(filepath.Join(h, ".claude-lab", "skills", "recomp")); err == nil {
		t.Fatal("lab received a skill it never had")
	}
	if !linkAt(t, filepath.Join(h, ".claude-work", "skills", "recomp"), item) {
		t.Fatal("work lost its skill")
	}
}

// profile rm refuses while [installed] names the profile.
func TestProfileRmRefusesInstalledTarget(t *testing.T) {
	h, _ := installWorld(t, "")
	vaultRun(t, "install", "recomp", "claude", "--profile", "work")
	if _, code := quiet(t, func() int { return run([]string{"profile", "rm", "work"}) }); code != 1 {
		t.Fatal("profile rm did not exit 1")
	}
	if _, err := loadConfig(); err != nil {
		t.Fatal(err)
	}
	_ = h
}
