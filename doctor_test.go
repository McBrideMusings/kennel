package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doctor --fix makes the profile links, share links and kennel's hook files
// that link, share apply and setup apply made, writes its confirmations to
// stderr, and its stdout is the report of the check that follows.
func TestDoctorFixCreatesWhatSetupLinkAndShareDid(t *testing.T) {
	h, cfg, err := profileSandbox(t, "[profiles.work]\ncodex = \"~/.codex-work\"\n"+
		"[shares.notes]\nsource = \"~/cbase/b\"\nlinks = [\"~/elsewhere/b\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	var out string
	var code int
	errOut, _ := capture(t, &os.Stderr, func() int {
		out, code = quiet(t, func() int { return cmdDoctor(cfg, []string{"--fix"}) })
		return 0
	})
	if got, _ := os.Readlink(filepath.Join(h, ".codex-work", "a")); got != filepath.Join(h, "cbase", "a") {
		t.Fatalf("profile link not made: %q\nstderr:\n%s", got, errOut)
	}
	if got, _ := os.Readlink(filepath.Join(h, "elsewhere", "b")); got != filepath.Join(h, "cbase", "b") {
		t.Fatalf("share link not made: %q", got)
	}
	if _, err := os.Stat(filepath.Join(h, "cbase", "hooks.json")); err != nil {
		t.Fatalf("codex hooks.json not written: %v", err)
	}
	if !strings.Contains(errOut, "linked    ~/.codex-work/a") || !strings.Contains(errOut, "wrote     codex hooks") {
		t.Fatalf("confirmations missing from stderr:\n%s", errOut)
	}
	if strings.Contains(out, "linked ") || !strings.Contains(out, "Symlinks") || strings.Contains(out, "unchanged") {
		t.Fatalf("stdout should be the report alone:\n%s", out)
	}
	if strings.Contains(out, "FAIL  codex") || strings.Contains(out, "out of date") {
		t.Fatalf("a fixed item still fails (exit %d):\n%s", code, out)
	}
}

func TestDoctorJSON(t *testing.T) {
	_, cfg, err := profileSandbox(t, "[profiles.work]\ncodex = \"~/.codex-work\"\n")
	if err != nil {
		t.Fatal(err)
	}
	out, code := quiet(t, func() int { return cmdDoctor(cfg, []string{"--json"}) })
	var r doctorReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if code != 1 || r.Problems == 0 || r.Sections[1].Name != "Symlinks" || r.Sections[1].Checks[0].OK {
		t.Fatalf("code %d report %+v", code, r)
	}
	if _, code := quiet(t, func() int { return cmdDoctor(cfg, []string{"--fxi"}) }); code != 1 {
		t.Fatal("unknown doctor flag accepted")
	}
}

func TestUnknownCommandSuggests(t *testing.T) {
	errOut, _ := capture(t, &os.Stderr, func() int {
		if code := run([]string{"doctr"}); code != 2 {
			t.Errorf("exit %d, want 2", code)
		}
		return 0
	})
	if !strings.Contains(errOut, "did you mean `kennel doctor`") {
		t.Fatalf("stderr %q", errOut)
	}
}

// Every command a word replaced is an unknown command now, so a script that
// still names one fails loudly instead of doing something else.
func TestRemovedCommandsAreUnknown(t *testing.T) {
	if _, _, err := profileSandbox(t, "[profiles.work]\ncodex = \"~/.codex-work\"\n"); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"use", "which", "homes", "link", "setup", "init", "file", "compat"} {
		errOut, _ := capture(t, &os.Stderr, func() int {
			if code := run([]string{word}); code != 2 {
				t.Errorf("kennel %s exit %d, want 2", word, code)
			}
			return 0
		})
		if !strings.Contains(errOut, "unknown command") && !strings.Contains(errOut, "kennel route") {
			t.Errorf("kennel %s: stderr %q", word, errOut)
		}
	}
}
