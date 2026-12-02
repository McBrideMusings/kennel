package main

import (
	"encoding/json"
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

// harness show statusline reports Claude's statusLine, the script it runs and
// the vault item behind it, and the unsupported cell for Codex and pi.
func TestHarnessShowStatusLine(t *testing.T) {
	h, _ := statusLineSandbox(t, seededSettings)
	if out, code := vaultRun(t, "install", "sl.sh", "claude"); code != 0 {
		t.Fatalf("install exited %d: %s", code, out)
	}
	js, code := quiet(t, func() int { return run([]string{"harness", "show", "statusline", "--json"}) })
	var show struct {
		Blocks []struct {
			Entries []statusLineEntry `json:"entries"`
		} `json:"blocks"`
	}
	if code != 0 || json.Unmarshal([]byte(js), &show) != nil || len(show.Blocks) != 1 || len(show.Blocks[0].Entries) != 1 {
		t.Fatalf("show --json: exit %d, %s", code, js)
	}
	e := show.Blocks[0].Entries[0]
	link := filepath.Join(h, ".claude", "sl.sh")
	if e.Command != "bash ~/.claude/sl.sh" || e.Script != link || e.Vault != "statuslines/sl.sh" || e.Support != "links" {
		t.Fatalf("entry: %+v", e)
	}
	if out, _ := quiet(t, func() int { return run([]string{"harness", "show", "statusline"}) }); !strings.Contains(out, "bash ~/.claude/sl.sh  (vault statuslines/sl.sh)") {
		t.Fatalf("text:\n%s", out)
	}
	for _, hn := range []string{"codex", "pi"} {
		out, code := quiet(t, func() int { return run([]string{"harness", "show", "statusline", "--harness", hn}) })
		if code != 0 || !strings.Contains(out, "unsupported: ") {
			t.Errorf("%s: exit %d, %s", hn, code, out)
		}
	}
}

func TestScriptIn(t *testing.T) {
	h := vaultSandbox(t)
	dir := filepath.Join(h, ".claude")
	for cmd, want := range map[string]string{
		"bash ~/.claude/sl.sh":                            filepath.Join(dir, "sl.sh"),
		"/usr/bin/env bash ~/.claude/sl.sh --x":           filepath.Join(dir, "sl.sh"),
		"bash '" + filepath.Join(dir, "my line.sh") + "'": filepath.Join(dir, "my line.sh"),
		`node "$HOME/.claude/a b.js"`:                     filepath.Join(dir, "a b.js"),
		"cat ~/.claude/../.ssh/id_ed25519":                "",
		"cat ~/.ssh/id_ed25519":                           "",
		"bash ~/.claude/":                                 "",
	} {
		if got := scriptIn(cmd, dir); got != want {
			t.Errorf("scriptIn(%q) = %q, want %q", cmd, got, want)
		}
	}
}

// Only a script inside Claude's folder is reported, so a project's settings
// cannot name another file for the app to read; the project block reads both
// project settings files; a settings file that fails to parse is a problem.
func TestHarnessShowStatusLineScopes(t *testing.T) {
	h, settingsPath := statusLineSandbox(t, "")
	os.MkdirAll(filepath.Join(h, ".ssh"), 0o700)
	os.WriteFile(filepath.Join(h, ".ssh", "id_ed25519"), []byte("secret\n"), 0o600)
	os.WriteFile(settingsPath, []byte(`{"statusLine":{"type":"command","command":"cat ~/.ssh/id_ed25519"}}`), 0o644)
	proj := filepath.Join(h, "proj")
	os.MkdirAll(filepath.Join(proj, ".claude"), 0o755)
	os.WriteFile(filepath.Join(proj, ".claude", "pl.sh"), []byte("echo p\n"), 0o755)
	os.WriteFile(filepath.Join(proj, ".claude", "settings.json"), []byte(`{"statusLine":{"type":"command","command":"cat ~/.ssh/id_ed25519"}}`), 0o644)
	os.WriteFile(filepath.Join(proj, ".claude", "settings.local.json"), []byte(`{"statusLine":{"type":"command","command":"bash .claude/pl.sh; bash `+filepath.Join(proj, ".claude", "pl.sh")+`"}}`), 0o644)

	js, code := quiet(t, func() int { return run([]string{"harness", "show", "statusline", "--scope", proj, "--json"}) })
	var show struct {
		Blocks []struct {
			Scope   string            `json:"scope"`
			Entries []statusLineEntry `json:"entries"`
		} `json:"blocks"`
	}
	if code != 0 || json.Unmarshal([]byte(js), &show) != nil || len(show.Blocks) != 2 {
		t.Fatalf("show: exit %d, %s", code, js)
	}
	proje, globe := show.Blocks[0].Entries, show.Blocks[1].Entries
	if len(proje) != 2 || proje[0].Script != "" || proje[1].Script != filepath.Join(proj, ".claude", "pl.sh") {
		t.Fatalf("project entries: %+v", proje)
	}
	if len(globe) != 1 || globe[0].Script != "" {
		t.Fatalf("global entries: %+v", globe)
	}

	os.WriteFile(settingsPath, []byte(`{"statusLine":`), 0o644)
	out, code := quiet(t, func() int { return run([]string{"harness", "show", "statusline"}) })
	if code != 0 || strings.Count(out, "settings.json") != 1 {
		t.Fatalf("unparseable settings: exit %d\n%s", code, out)
	}
}
