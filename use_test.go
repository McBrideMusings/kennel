package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// use with the path / writes the row every folder falls back to, a longer
// route still wins, a path is read only right after the profile, and an end
// time typed without --until is refused with the flag form.
func TestUsePathAndUntilHint(t *testing.T) {
	h, cfg, err := shareSandbox(t, "[profiles.personal]\n[profiles.work]\nclaude = \"~/.claude-work\"\n")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(routesPath(), []byte("~/Work personal\n"), 0o644)
	if _, code := quiet(t, func() int { return cmdUse(cfg, []string{"work", "/"}) }); code != 0 {
		t.Fatal("use work / failed")
	}
	lines, _ := readRoutes()
	last := lines[len(lines)-1]
	exp, _ := expiryTime(last.expires)
	if last.path != "/" || last.profile != "work" || time.Until(exp).Round(time.Hour) != 24*time.Hour {
		t.Errorf("default row %q, want / work for 1d", last.format())
	}
	if got := resolve(cfg, lines, filepath.Join(h, "elsewhere"))["claude"]; got != "work" {
		t.Errorf("an unrouted folder got %q, want the default work", got)
	}
	if got := resolve(cfg, lines, filepath.Join(h, "Work", "x"))["claude"]; got != "personal" {
		t.Errorf("~/Work/x got %q, want its own route personal", got)
	}
	if _, code := quiet(t, func() int { return cmdUse(cfg, []string{"personal", "~/Work/y", "--permanent"}) }); code != 0 {
		t.Fatal("use personal ~/Work/y failed")
	}
	lines, _ = readRoutes()
	if got := lines[len(lines)-1].format(); got != "~/Work/y personal" {
		t.Errorf("use with a path wrote %q, want ~/Work/y personal", got)
	}
	for _, args := range [][]string{{"work", "3h"}, {"work", "wed"}, {"work", "until", "wed"}} {
		errOut, code := capture(t, &os.Stderr, func() int { return cmdUse(cfg, args) })
		if code == 0 || !strings.Contains(errOut, "--until") {
			t.Errorf("use %v: exit %d, stderr %q; want a refusal naming --until", args, code, errOut)
		}
	}
	for _, args := range [][]string{{"work", "--until", "1d", "--permanent"}, {"work", "--permanent", "--until="}, {"work", "--until", ""}, {"work", "claude", "~/x"}, {"work", "~/x", "/y"}} {
		if _, code := quiet(t, func() int { return cmdUse(cfg, args) }); code == 0 {
			t.Errorf("use %q succeeded; want a refusal", args)
		}
	}
}
