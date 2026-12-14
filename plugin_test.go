package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pluginSandbox adds a plugin "relay" to the hook sandbox's Claude skills
// folder: hooks/hooks.json with a Stop hook in the docs' quoted root form and
// a PreToolUse group 0, and plugin.json's inline hooks adding a SessionStart
// hook in the bare $CLAUDE_PLUGIN_ROOT form. Each script writes the plugin
// root it sees to ~/seen-root.
func pluginSandbox(t *testing.T, hooksTable string) (string, *Config, string) {
	t.Helper()
	h, cfg := hookSandbox(t, hooksTable)
	root := filepath.Join(h, ".claude", "skills", "relay")
	write := func(rel, body string, mode os.FileMode) {
		p := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("SKILL.md", "---\nname: relay\n---\n", 0o644)
	write(".claude-plugin/plugin.json", `{"name": "relay", "hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "bash $CLAUDE_PLUGIN_ROOT/hooks/start.sh"}]}]}}`, 0o644)
	write("hooks/hooks.json", `{"hooks": {
  "Stop": [{"hooks": [{"type": "command", "command": "bash \"${CLAUDE_PLUGIN_ROOT}\"/hooks/stop.sh", "timeout": 7}]}],
  "PreToolUse": [{"matcher": "Read", "hooks": [{"type": "command", "command": "bash ${CLAUDE_PLUGIN_ROOT}/hooks/stop.sh"}]}]
}}`, 0o644)
	script := "#!/bin/bash\n# kennel-hook: portable\ncat >/dev/null\nprintf '%s|%s' \"$CLAUDE_PLUGIN_ROOT\" \"$CLAUDE_PLUGIN_DATA\" > \"$HOME/seen-root\"\n"
	write("hooks/stop.sh", script, 0o755)
	write("hooks/start.sh", script, 0o755)
	return h, cfg, root
}

func pluginHandlers(hs []hookHandler) []hookHandler {
	var out []hookHandler
	for _, h := range hs {
		if h.Plugin != "" {
			out = append(out, h)
		}
	}
	return out
}

// Every root spelling finds its script, so the tag (and with it Codex and
// pi) is right; plugin.json's hooks merge with hooks/hooks.json's.
func TestPluginHooksRead(t *testing.T) {
	_, cfg, root := pluginSandbox(t, "")
	hs, err := readClaudeHooks(cfg, toolBase(cfg, "claude"))
	if err != nil {
		t.Fatal(err)
	}
	ps := pluginHandlers(hs)
	if len(ps) != 3 {
		t.Fatalf("plugin handlers = %+v", ps)
	}
	want := []struct{ ev, script string }{{"Stop", "stop.sh"}, {"PreToolUse", "stop.sh"}, {"SessionStart", "start.sh"}}
	for i, w := range want {
		p := ps[i]
		if p.Event != w.ev || p.Script != filepath.Join(root, "hooks", w.script) || p.Tag != tagPortable || p.Plugin != "relay" || p.PluginRoot != root || p.Problem != "" {
			t.Errorf("handler %d = %+v, want %s running %s", i, p, w.ev, w.script)
		}
	}
	if ps[0].Group == ps[2].Group && ps[0].Event == ps[2].Event {
		t.Error("two sources share a group")
	}
}

// A machine with a plugin and no settings.json still has the plugin's hooks.
func TestPluginHooksWithoutSettings(t *testing.T) {
	h, cfg, _ := pluginSandbox(t, "")
	os.Remove(filepath.Join(h, ".claude", "settings.json"))
	hs, err := readClaudeHooks(cfg, toolBase(cfg, "claude"))
	if err != nil || len(pluginHandlers(hs)) != 3 || len(hs) != 3 {
		t.Fatalf("handlers %+v, err %v", hs, err)
	}
}

// A plugin its home's settings.json turns off sends no hooks anywhere.
func TestPluginHooksSkipDisabled(t *testing.T) {
	h, cfg, _ := pluginSandbox(t, "")
	os.WriteFile(filepath.Join(h, ".claude", "settings.json"), []byte(`{"enabledPlugins": {"relay@skills-dir": false}}`), 0o644)
	hs, err := readClaudeHooks(cfg, toolBase(cfg, "claude"))
	if err != nil || len(pluginHandlers(hs)) != 0 {
		t.Fatalf("handlers %+v, err %v", hs, err)
	}
}

// A plugin.json that does not parse stands as one problem, and the others still read.
func TestPluginHooksBadManifest(t *testing.T) {
	h, cfg, _ := pluginSandbox(t, "")
	bad := filepath.Join(h, ".claude", "skills", "broken", ".claude-plugin")
	os.MkdirAll(bad, 0o755)
	os.WriteFile(filepath.Join(bad, "plugin.json"), []byte("{"), 0o644)
	hs, _ := readClaudeHooks(cfg, toolBase(cfg, "claude"))
	ps := pluginHandlers(hs)
	if len(ps) != 4 || ps[0].Plugin != "broken" || ps[0].Problem == "" {
		t.Fatalf("handlers %+v", ps)
	}
}

// Codex gets the plugin's hooks in their own groups (its PreToolUse group 0
// keeps its Read matcher beside settings.json's group 0), a stale entry
// kennel wrapped is replaced rather than kept, and a second run changes
// nothing.
func TestPluginHooksCodex(t *testing.T) {
	h, cfg, root := pluginSandbox(t, "[hooks]\ncodex = true\n")
	path := filepath.Join(h, ".codex", "hooks.json")
	stale := `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "kennel hook codex -- /bin/sh -c 'bash /gone/hooks/stop.sh'"}]}]}}`
	os.WriteFile(path, []byte(stale), 0o644)
	if _, code := quiet(t, func() int { return cmdSetup(cfg, []string{"apply"}) }); code != 0 {
		t.Fatalf("apply exited %d", code)
	}
	first, _ := os.ReadFile(path)
	all := string(first)
	if strings.Contains(all, "/gone/") {
		t.Fatalf("kept a stale generated entry:\n%s", all)
	}
	var f codexFile
	if err := json.Unmarshal(first, &f); err != nil {
		t.Fatal(err)
	}
	var matchers []string
	for _, g := range f.Hooks["PreToolUse"] {
		matchers = append(matchers, g.Matcher)
	}
	if strings.Join(matchers, ",") != "Bash,Edit|Write|apply_patch,Read" {
		t.Fatalf("PreToolUse matchers = %v", matchers)
	}
	if len(f.Hooks["Stop"]) != 1 || len(f.Hooks["Stop"][0].Hooks) != 1 {
		t.Fatalf("Stop groups:\n%s", all)
	}
	var gen codexHandler
	json.Unmarshal(f.Hooks["Stop"][0].Hooks[0], &gen)
	if gen.Timeout != 7 || !strings.Contains(gen.Command, "CLAUDE_PLUGIN_ROOT") {
		t.Fatalf("Stop handler %+v", gen)
	}
	if _, code := quiet(t, func() int { return cmdSetup(cfg, []string{"apply"}) }); code != 0 {
		t.Fatal("second apply failed")
	}
	if second, _ := os.ReadFile(path); !bytes.Equal(first, second) {
		t.Fatalf("second apply changed hooks.json:\n%s\n---\n%s", first, second)
	}

	// The generated command runs the script with the variables Claude would set.
	m := wrappedCommand.FindStringSubmatch(gen.Command)
	inner, ok := shellUnquote(m[3])
	if !ok {
		t.Fatalf("cannot unquote %q", m[3])
	}
	c := exec.Command("/bin/sh", "-c", inner)
	c.Env = append(os.Environ(), "CLAUDE_PLUGIN_ROOT=")
	c.Stdin = strings.NewReader("{}")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", inner, err, out)
	}
	seen, _ := os.ReadFile(filepath.Join(h, "seen-root"))
	if want := root + "|" + filepath.Join(h, ".claude", "plugins", "data", "relay-skills-dir"); string(seen) != want {
		t.Fatalf("script saw %q, want %q", seen, want)
	}

	// harness show marks the plugin's Codex entries as kennel's.
	sc, err := resolveScope(cfg, "global", "codex")
	if err != nil {
		t.Fatal(err)
	}
	es, _ := sc.hooks("global")
	n := 0
	for _, e := range es {
		if strings.Contains(e.Command, "CLAUDE_PLUGIN_ROOT") {
			n++
			if !e.Generated {
				t.Errorf("plugin entry not marked generated: %+v", e)
			}
		}
	}
	if n != 3 {
		t.Fatalf("codex harness show lists %d plugin entries", n)
	}
}

// pi's hook list and Claude's harness show both carry the plugin's hooks.
func TestPluginHooksPiAndHarnessShow(t *testing.T) {
	_, cfg, root := pluginSandbox(t, "[hooks]\npi = true\n"+noContexts)
	out, _ := quiet(t, func() int { return cmdHook([]string{"list", "pi"}) })
	var items []struct{ Event, Script string }
	json.Unmarshal([]byte(out), &items)
	n := 0
	for _, it := range items {
		if strings.HasPrefix(it.Script, root) {
			n++
		}
	}
	if n != 2 { // pi fires no Stop
		t.Fatalf("hook list pi carries %d plugin hooks:\n%s", n, out)
	}
	sc, err := resolveScope(cfg, "global", "claude")
	if err != nil {
		t.Fatal(err)
	}
	es, _ := sc.hooks("global")
	n = 0
	for _, e := range es {
		if e.Plugin == "relay" {
			n++
			want := filepath.Join(root, "hooks", "hooks.json")
			if e.Event == "SessionStart" {
				want = filepath.Join(root, ".claude-plugin", "plugin.json")
			}
			if e.File != want {
				t.Errorf("%s hook file = %s, want %s", e.Event, e.File, want)
			}
		}
	}
	if n != 3 {
		t.Fatalf("claude harness show lists %d plugin hooks: %+v", n, es)
	}
}

// fakeClaude puts a claude on PATH whose plugin validate --json fails for a
// folder named bad and passes any other, and logs the CLAUDE_CONFIG_DIR each
// run got to ~/claude-homes.
func fakeClaude(t *testing.T, h string) {
	t.Helper()
	bin := filepath.Join(h, "bin")
	os.MkdirAll(bin, 0o755)
	script := `#!/bin/sh
echo "$CLAUDE_CONFIG_DIR" >> "$HOME/claude-homes"
mkdir -p "$CLAUDE_CONFIG_DIR" && echo '{}' > "$CLAUDE_CONFIG_DIR/.claude.json"
[ "$2 $3" = "validate --json" ] || exit 2
case "$4" in
*/bad) echo '{"success":false,"manifest":{"file":"'"$4"'/.claude-plugin/plugin.json","errors":[]},"contents":[{"file":"'"$4"'/hooks/hooks.json","errors":[{"path":"json","message":"Invalid JSON syntax"}]}]}'; exit 1;;
*) echo '{"success":true,"manifest":{"errors":[]},"contents":[]}';;
esac
`
	os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
}

func pluginChecks(t *testing.T, cfg *Config) []doctorCheck {
	t.Helper()
	r := doctorChecks(cfg, true)
	for _, s := range r.Sections {
		if s.Name == "Plugins" {
			return s.Checks
		}
	}
	t.Fatal("no Plugins section")
	return nil
}

// Doctor validates each plugin and reads whether its home turns it off,
// writing nothing into a Claude home.
func TestDoctorPlugins(t *testing.T) {
	h, cfg, _ := pluginSandbox(t, "")
	skills := filepath.Join(h, ".claude", "skills")
	for _, name := range []string{"bad", "off"} {
		d := filepath.Join(skills, name, ".claude-plugin")
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "plugin.json"), []byte(`{"name": "`+name+`"}`), 0o644)
	}
	settings := filepath.Join(h, ".claude", "settings.json")
	var s map[string]any
	b, _ := os.ReadFile(settings)
	json.Unmarshal(b, &s)
	s["enabledPlugins"] = map[string]any{"off@skills-dir": false, "relay@skills-dir": true}
	b, _ = json.Marshal(s)
	os.WriteFile(settings, b, 0o644)
	before := snapshot(t, filepath.Join(h, ".claude"))

	byName := func(cs []doctorCheck) map[string]doctorCheck {
		got := map[string]doctorCheck{}
		for _, c := range cs {
			if !c.Info {
				got[filepath.Base(strings.SplitN(c.Text, ":", 2)[0])] = c
			}
		}
		return got
	}

	t.Setenv("PATH", "/nonexistent")
	cs := pluginChecks(t, cfg)
	got := byName(cs)
	if last := cs[len(cs)-1]; !last.Info || !strings.Contains(last.Text, "claude is not on PATH, so 3 plugin(s)") {
		t.Fatalf("without claude: %+v", cs)
	}
	if !got["relay"].OK || got["off"].OK || !got["bad"].OK {
		t.Fatalf("without claude: %+v", cs)
	}

	fakeClaude(t, h)
	got = byName(pluginChecks(t, cfg))
	if c := got["bad"]; c.OK || !strings.Contains(c.Text, "hooks/hooks.json: json: Invalid JSON syntax") {
		t.Errorf("bad: %+v", c)
	}
	if c := got["off"]; c.OK || !strings.Contains(c.Text, "turns off@skills-dir off") {
		t.Errorf("off: %+v", c)
	}
	if c := got["relay"]; !c.OK || !strings.Contains(c.Text, "loads relay@skills-dir") {
		t.Errorf("relay: %+v", c)
	}
	homes, _ := os.ReadFile(filepath.Join(h, "claude-homes"))
	for _, d := range strings.Fields(string(homes)) {
		if strings.HasPrefix(d, h) || d == "" {
			t.Errorf("claude ran with CLAUDE_CONFIG_DIR %q", d)
		}
		if _, err := os.Stat(d); err == nil {
			t.Errorf("throwaway home %s left behind", d)
		}
	}
	if len(strings.Fields(string(homes))) != 3 {
		t.Errorf("claude ran %d times: %q", len(strings.Fields(string(homes))), homes)
	}
	if after := snapshot(t, filepath.Join(h, ".claude")); !equalMaps(after, before) {
		t.Error("doctor changed a file in the Claude home")
	}
}

// vault ls labels a skill that is a plugin; vault install checks the plugin row.
func TestVaultLsLabelsPlugin(t *testing.T) {
	h := vaultSandbox(t)
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte("[tools.claude]\nbase = \"~/.claude\"\nshared = []\n"), 0o644)
	skill := filepath.Join(h, ".claude", "skills", "relay")
	os.MkdirAll(filepath.Join(skill, ".claude-plugin"), 0o755)
	os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("x\n"), 0o644)
	os.WriteFile(filepath.Join(skill, ".claude-plugin", "plugin.json"), []byte(`{"name":"relay"}`), 0o644)
	plain := filepath.Join(h, ".claude", "skills", "plain")
	os.MkdirAll(plain, 0o755)
	os.WriteFile(filepath.Join(plain, "SKILL.md"), []byte("y\n"), 0o644)
	for _, p := range []string{"~/.claude/skills/relay", "~/.claude/skills/plain"} {
		if out, code := vaultRun(t, "add", p); code != 0 {
			t.Fatalf("vault add %s: %s", p, out)
		}
	}
	out, _ := vaultRun(t, "ls")
	if !strings.Contains(out, "skills/relay  (plugin)  linked:") || strings.Contains(out, "skills/plain  (plugin)") {
		t.Fatalf("vault ls:\n%s", out)
	}
	out, _ = vaultRun(t, "ls", "--json")
	var l vaultList
	json.Unmarshal([]byte(out), &l)
	for _, it := range l.Skills {
		if it.Plugin != (it.Name == "relay") {
			t.Errorf("%s plugin = %v", it.Name, it.Plugin)
		}
	}
	if c, err := compatCell("plugin", "codex"); err != nil || c.Support != Links {
		t.Fatalf("plugin row for codex: %+v %v", c, err)
	}
}
