package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func contextSandbox(t *testing.T, table string) *Config {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("KENNEL_CONFIG_DIR", filepath.Join(h, ".cfg"))
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(table), 0o644)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The built-ins exist with no config; a table replaces only the keys it sets.
func TestContextsMergeOverBuiltins(t *testing.T) {
	cfg := contextSandbox(t, "[contexts.rex]\ndetect = 'true'\n[contexts.mine]\ndetect = 'false'\nfile = \"notes.md\"\n")
	rex := cfg.Contexts["rex"]
	if rex.Detect != "true" || !strings.Contains(rex.Text, "rex-place") || !rex.BuiltIn {
		t.Fatalf("rex = %+v", rex)
	}
	if w := cfg.Contexts["wheel"]; w == nil || w.injects() || !strings.Contains(w.Detect, "WHEEL_PANE") || !strings.Contains(w.Detect, "WH_RUN") {
		t.Fatalf("wheel = %+v", w)
	}
	if m := cfg.Contexts["mine"]; m.File != filepath.Join(configDir(), "notes.md") {
		t.Fatalf("relative file = %q", m.File)
	}
}

func TestContextsRejectBadEntries(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("KENNEL_CONFIG_DIR", h)
	os.WriteFile(filepath.Join(h, "config.toml"), []byte("[contexts.a]\ntext = \"x\"\n[contexts.rex]\ntext = \"x\"\nfile = \"y\"\n"), 0o644)
	_, err := loadConfig()
	if err == nil || !strings.Contains(err.Error(), "[contexts.a] needs `detect`") || !strings.Contains(err.Error(), "both text and file") {
		t.Fatalf("err = %v", err)
	}
}

// Every match injects its text, in name order; a slow detection is cut at
// the budget and counts as no match; a context without text never runs.
func TestDetectContexts(t *testing.T) {
	cfg := contextSandbox(t, `
[contexts.rex]
detect = '[ "$TERM_PROGRAM" = rex ]'
[contexts.alpha]
detect = 'true'
text = "alpha text"
[contexts.slow]
detect = 'sleep 5'
text = "never"
[contexts.notext]
detect = 'touch "$HOME/ran"'
text = ""
`)
	t.Setenv("TERM_PROGRAM", "rex")
	start := time.Now()
	ds := detectContexts(cfg, 300*time.Millisecond)
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("detection took %s; the budget did not stop sleep", el)
	}
	text, problems := contextInjection(cfg, ds)
	if !strings.HasPrefix(text, "alpha text\n\nRex panes:") || strings.Contains(text, "never") {
		t.Fatalf("text = %q", text)
	}
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "slow: detect ran past") {
		t.Fatalf("problems = %q", problems)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "ran")); err == nil {
		t.Fatal("a context with no text ran its detection")
	}
	t.Setenv("TERM_PROGRAM", "xterm")
	t.Setenv("REX_BLOCK", "")
	if text, _ := contextInjection(cfg, detectContexts(cfg, time.Second)); strings.Contains(text, "Rex panes") {
		t.Fatalf("rex text outside rex: %q", text)
	}
}

// The hook prints Claude's SessionStart JSON only on a match, and exits 0
// even on a broken config.
func TestContextHookOutput(t *testing.T) {
	contextSandbox(t, "")
	t.Setenv("TERM_PROGRAM", "rex")
	out, code := quiet(t, contextHook)
	var v struct {
		HSO struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.HSO.Event != "SessionStart" || !strings.Contains(v.HSO.Context, "rex-place") {
		t.Fatalf("code %d out %q", code, out)
	}
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("REX_BLOCK", "")
	t.Setenv("WHEEL_PANE", "x")
	if out, _ := quiet(t, contextHook); out != "" {
		t.Fatalf("wheel has no text, yet hook printed %q", out)
	}
	os.WriteFile(configPath(), []byte("[[broken"), 0o644)
	if out, code := quiet(t, contextHook); code != 0 || out != "" {
		t.Fatalf("broken config: code %d out %q", code, out)
	}
}

func TestClaudeSettingsContextHook(t *testing.T) {
	out, err := claudeSettingsJSON([]byte(`{}`), "/bin/kennel", true, true)
	if err != nil {
		t.Fatal(err)
	}
	var s claudeSettings
	json.Unmarshal(out, &s)
	ss := s.Hooks["SessionStart"]
	if len(ss) != 1 || len(ss[0].Hooks) != 2 || ss[0].Hooks[1].Command != "'/bin/kennel' hook context" || ss[0].Hooks[1].Timeout != contextHookTimeout {
		t.Fatalf("SessionStart:\n%s", out)
	}
	// The older spelling, in files an earlier setup wrote, still reads as kennel's.
	if !kennelOwn("'/bin/kennel' context hook") || ownSubcommand("'/k/kennel' hook codex -- /bin/sh -c ''\\''/k/kennel'\\'' context hook'") != "hook context" {
		t.Fatal("context hook not recognised as kennel's own")
	}
	off, _ := claudeSettingsJSON(out, "/bin/kennel", false, false)
	if strings.Contains(string(off), "hook context") || strings.Contains(string(off), "SessionStart") {
		t.Fatalf("context hook kept with no context text:\n%s", off)
	}
}

// With [hooks] off, a context with text still reaches Codex and pi, alone:
// none of Claude's other shared hooks go with it, and pi's extension does
// not block tool calls when its list fails to load.
func TestContextHookReachesCodexAndPiWithoutOptIn(t *testing.T) {
	h, cfg := hookSandbox(t, "")
	os.MkdirAll(filepath.Join(h, ".pi", "agent"), 0o755)
	if _, code := quiet(t, func() int { return cmdSetup(cfg, []string{"apply"}) }); code != 0 {
		t.Fatalf("apply exited %d", code)
	}
	b, _ := os.ReadFile(filepath.Join(h, ".codex", "hooks.json"))
	var f codexFile
	json.Unmarshal(b, &f)
	all := string(b)
	if !strings.Contains(all, "hook context") || strings.Contains(all, "path-guard.sh") || strings.Contains(all, "guard.sh'") {
		t.Fatalf("hooks.json:\n%s", all)
	}
	if ss := f.Hooks["SessionStart"]; len(ss) != 2 || !strings.Contains(all, "herdr-agent-state.sh") {
		t.Fatalf("SessionStart groups:\n%s", all)
	}
	out, _ := quiet(t, func() int { return cmdHook([]string{"list", "pi"}) })
	var items []struct{ Event, Command string }
	json.Unmarshal([]byte(out), &items)
	if len(items) != 1 || items[0].Event != "SessionStart" || !strings.Contains(items[0].Command, "hook context") {
		t.Fatalf("list pi = %s", out)
	}
	ext, _ := os.ReadFile(filepath.Join(h, ".pi", "agent", "extensions", "kennel-hooks.ts"))
	if !strings.Contains(string(ext), "const GUARDS = false;") || !strings.Contains(string(ext), `sections["kennel-context"]`) {
		t.Fatalf("extension:\n%s", ext)
	}
}

// One window: Bazzite above shell (32/68) on the right; on the left a
// pane beside a stack of two.
const rexWindowFixture = `{
 "session_id": "session:s1", "window_id": "window:w1", "label": "GTA",
 "layers": [{"kind": "tiled", "layout": {"split": {"direction": "horizontal", "ratio": 0.7,
   "before": {"split": {"direction": "horizontal", "ratio": 0.45,
     "before": {"block_id": "block:lead01"},
     "after": {"split": {"direction": "vertical", "ratio": 0.3,
       "before": {"block_id": "block:top002"}, "after": {"block_id": "block:bot003"}}}}},
   "after": {"split": {"direction": "vertical", "ratio": 0.32,
     "before": {"block_id": "block:bazz04"}, "after": {"block_id": "block:shel05"}}}}},
  "blocks": [{"block_id": "block:lead01", "label": "lead"}, {"block_id": "block:top002", "label": "top"},
   {"block_id": "block:bot003", "label": "bottom"}, {"block_id": "block:bazz04", "label": "Bazzite"},
   {"block_id": "block:shel05", "label": "shell"}]}]}`

func TestRexPlacement(t *testing.T) {
	var w rexWindow
	if err := json.Unmarshal([]byte(rexWindowFixture), &w); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		block, side, neighbour string
		ratio                  int
		exact                  bool
	}{
		{"bazz04", "above", "block:shel05", 32, true},
		{"shel05", "below", "block:bazz04", 68, true},
		{"bot003", "below", "block:top002", 70, true},
		{"lead01", "left", "block:top002", 45, false},
	} {
		p, err := placeIn(w, c.block)
		if err != nil {
			t.Fatal(err)
		}
		if p.Side != c.side || p.Neighbour != c.neighbour || p.Ratio != c.ratio || p.Exact != c.exact || p.Window != "window:w1" || p.Session != "session:s1" {
			t.Errorf("%s: %+v", c.block, p)
		}
	}
	p, _ := placeIn(w, "bazz04")
	if p.Restore != "rex run -s session:s1 -w window:w1 -b block:shel05 --split above --ratio 32 --label 'Bazzite' -- <command>" {
		t.Errorf("restore = %s", p.Restore)
	}
	if _, err := placeIn(w, "nope99"); err == nil {
		t.Error("missing block placed")
	}
	var one rexWindow
	json.Unmarshal([]byte(`{"layers":[{"kind":"tiled","layout":{"block_id":"block:only01"}}]}`), &one)
	if _, err := placeIn(one, "only01"); err == nil || !strings.Contains(err.Error(), "only block") {
		t.Errorf("lone block: %v", err)
	}
}

// A profile home that owns its hooks.json gets the context hook written
// into it, and apply exits 0 without [hooks].
func TestContextProfileOwnHomeGetsContextHook(t *testing.T) {
	h, _ := hookSandbox(t, "[profiles.work]\ncodex = \"~/.codex-work\"\n")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	_, code := quiet(t, func() int { return cmdSetup(cfg, []string{"apply"}) })
	b, rerr := os.ReadFile(filepath.Join(h, ".codex-work", "hooks.json"))
	if code != 0 || rerr != nil || !strings.Contains(string(b), "hook context") {
		t.Fatalf("code %d, hooks.json %q, err %v", code, b, rerr)
	}
}
