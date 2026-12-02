package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const seededSettings = `{
  "model": "opus",
  "hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "x.sh"}]}]},
  "env": {"A": "1"}
}
`

// statusLineSandbox is a vault holding statuslines/sl.sh and a Claude home
// whose settings.json holds settings.
func statusLineSandbox(t *testing.T, settings string) (h, settingsPath string) {
	t.Helper()
	h = vaultSandbox(t)
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(vaultConfig), 0o644)
	src := filepath.Join(h, "src", "sl.sh")
	os.MkdirAll(filepath.Dir(src), 0o755)
	os.WriteFile(src, []byte("#!/bin/bash\necho hi\n"), 0o755)
	if out, code := vaultRun(t, "add", src, "--kind", "statusline"); code != 0 {
		t.Fatalf("add exited %d: %s", code, out)
	}
	settingsPath = filepath.Join(h, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(settingsPath), 0o755)
	if settings != "" {
		os.WriteFile(settingsPath, []byte(settings), 0o644)
	}
	return h, settingsPath
}

func errRun(t *testing.T, args ...string) (string, int) {
	t.Helper()
	return capture(t, &os.Stderr, func() int { return run(args) })
}

func TestInstallStatusLine(t *testing.T) {
	h, settingsPath := statusLineSandbox(t, seededSettings)
	link := filepath.Join(h, ".claude", "sl.sh")
	if out, code := vaultRun(t, "install", "sl.sh", "claude"); code != 0 {
		t.Fatalf("install exited %d: %s", code, out)
	}
	if got, _ := os.Readlink(link); !strings.HasSuffix(got, filepath.Join("vault", "statuslines", "sl.sh")) {
		t.Fatalf("%s links to %q", link, got)
	}
	got, _ := os.ReadFile(settingsPath)
	want := `{
  "model": "opus",
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "x.sh"
          }
        ]
      }
    ]
  },
  "env": {
    "A": "1"
  },
  "statusLine": {
    "type": "command",
    "command": "bash ~/.claude/sl.sh"
  }
}
`
	if string(got) != want {
		t.Fatalf("settings.json:\n%s\nwant:\n%s", got, want)
	}

	// A second install changes no bytes.
	if out, code := vaultRun(t, "install", "sl.sh", "claude"); code != 0 || !strings.Contains(out, "Already installed") {
		t.Fatalf("second install: exit %d, %s", code, out)
	}
	if again, _ := os.ReadFile(settingsPath); string(again) != want {
		t.Fatalf("second install rewrote settings.json:\n%s", again)
	}

	// vault rm refuses while the installed link stands.
	if out, code := errRun(t, "vault", "rm", "sl.sh"); code != 1 || !strings.Contains(out, "sl.sh") {
		t.Fatalf("rm with a link standing: exit %d, %q", code, out)
	}
}

func TestInstallStatusLineNoSettings(t *testing.T) {
	_, settingsPath := statusLineSandbox(t, "")
	if out, code := vaultRun(t, "install", "sl.sh", "claude"); code != 0 {
		t.Fatalf("install exited %d: %s", code, out)
	}
	got, _ := os.ReadFile(settingsPath)
	if !strings.Contains(string(got), `"command": "bash ~/.claude/sl.sh"`) {
		t.Fatalf("settings.json:\n%s", got)
	}
}

// A statusLine running another command is named, and nothing changes.
func TestInstallStatusLineRefusesOther(t *testing.T) {
	seed := `{"statusLine": {"type": "command", "command": "bash ~/mine.sh"}}`
	h, settingsPath := statusLineSandbox(t, seed)
	out, code := errRun(t, "vault", "install", "sl.sh", "claude")
	if code != 1 || !strings.Contains(out, `statusLine already runs "bash ~/mine.sh"`) {
		t.Fatalf("install over another statusLine: exit %d, %q", code, out)
	}
	if got, _ := os.ReadFile(settingsPath); string(got) != seed {
		t.Fatalf("settings.json changed: %s", got)
	}
	if _, err := os.Lstat(filepath.Join(h, ".claude", "sl.sh")); err == nil {
		t.Fatal("a refused install made the link")
	}
}

func TestInstallStatusLineUnsupported(t *testing.T) {
	statusLineSandbox(t, "")
	for _, c := range []struct{ harness, want string }{
		{"codex", "statusline in codex: unsupported: "},
		{"pi", "statusline in pi: unsupported: "},
	} {
		if out, code := errRun(t, "vault", "install", "sl.sh", c.harness); code != 1 || !strings.Contains(out, c.want) {
			t.Errorf("install into %s: exit %d, %q", c.harness, code, out)
		}
	}
	if out, code := errRun(t, "vault", "install", "sl.sh", "claude", "--project", t.TempDir()); code != 1 || !strings.Contains(out, "--project links skills") {
		t.Errorf("install --project: exit %d, %q", code, out)
	}
}

func TestStatusLineCommand(t *testing.T) {
	h := vaultSandbox(t)
	for in, want := range map[string]string{
		filepath.Join(h, ".claude", "sl.sh"): "bash ~/.claude/sl.sh",
		filepath.Join(h, "my dir", "sl.sh"):  "bash '" + filepath.Join(h, "my dir", "sl.sh") + "'",
		filepath.Join(h, "it's", "sl.sh"):    "bash '" + filepath.Join(h, "it") + `'\''s/sl.sh'`,
	} {
		if got := statusLineCommand(in); got != want {
			t.Errorf("statusLineCommand(%q) = %q, want %q", in, got, want)
		}
	}
}

// A status line copies into a folder and unlinks into a recorded copy, like a
// snippet.
func TestStatusLineCopyAndUnlink(t *testing.T) {
	h, _ := statusLineSandbox(t, "")
	dir := filepath.Join(h, "w")
	os.MkdirAll(dir, 0o755)
	if out, code := vaultRun(t, "copy", "statuslines/sl.sh", dir); code != 0 {
		t.Fatalf("copy exited %d: %s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "sl.sh")); string(b) != "#!/bin/bash\necho hi\n" {
		t.Fatalf("copied file: %q", b)
	}
	if out, code := vaultRun(t, "install", "sl.sh", "claude"); code != 0 {
		t.Fatalf("install exited %d: %s", code, out)
	}
	link := filepath.Join(h, ".claude", "sl.sh")
	if out, code := vaultRun(t, "unlink", link); code != 0 {
		t.Fatalf("unlink exited %d: %s", code, out)
	}
	if fi, err := os.Lstat(link); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("after unlink %s: %v %v", link, fi, err)
	}
	cfg, err := loadConfig()
	if err != nil || cfg.Copied[link].Item != "statuslines/sl.sh" || cfg.Copied[filepath.Join(dir, "sl.sh")].Item != "statuslines/sl.sh" {
		t.Fatalf("[copied]: %v %+v", err, cfg.Copied)
	}
}
