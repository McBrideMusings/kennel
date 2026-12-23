package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A rule added here joins the vault's; one removed here leaves it; one
// another machine removed leaves this machine; the rest come from the vault.
func TestMergeRules(t *testing.T) {
	for _, c := range []struct {
		name               string
		base, local, vault []string
		want               []string
	}{
		{"new machine unions", nil, []string{"a"}, []string{"b"}, []string{"a", "b"}},
		{"added here", []string{"a"}, []string{"a", "c"}, []string{"a"}, []string{"a", "c"}},
		{"removed here", []string{"a", "b"}, []string{"a"}, []string{"a", "b"}, []string{"a"}},
		{"removed elsewhere", []string{"a", "b"}, []string{"a", "b"}, []string{"a"}, []string{"a"}},
		{"added elsewhere", []string{"a"}, []string{"a"}, []string{"a", "d"}, []string{"a", "d"}},
	} {
		if got := mergeRules(c.base, c.local, c.vault); !eq(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// A setting changed here wins; a machine that never synced takes the
// vault's value over its own.
func TestMergeSetting(t *testing.T) {
	if got := mergeSetting("never", "on-request", "never", true); got != "on-request" {
		t.Errorf("changed here: %q", got)
	}
	if got := mergeSetting("never", "never", "untrusted", true); got != "untrusted" {
		t.Errorf("changed elsewhere: %q", got)
	}
	if got := mergeSetting("", "on-request", "never", false); got != "never" {
		t.Errorf("first sync: %q", got)
	}
	if got := mergeSetting("", "on-request", "", false); got != "on-request" {
		t.Errorf("first sync, empty vault: %q", got)
	}
}

func TestHomeRule(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	for in, want := range map[string]string{
		"Edit(/" + h + "/work/**)": "Edit(~/work/**)",
		"Read(/" + h + ")":         "Read(~)",
		"Read(/" + h + "2/x)":      "Read(/" + h + "2/x)",
		"Bash(git status:*)":       "Bash(git status:*)",
	} {
		if got := homeRule(in); got != want {
			t.Errorf("homeRule(%q) = %q, want %q", in, got, want)
		}
	}
}

// Only allow, ask and deny change; other keys and permissions' own other
// keys keep their place, and an emptied list loses its key.
func TestSettingsWithPermissions(t *testing.T) {
	cur := []byte(`{
  "env": {"A": "1"},
  "permissions": {"defaultMode": "auto", "allow": ["Old"], "deny": ["Gone"]},
  "hooks": {}
}
`)
	got, err := settingsWithPermissions(cur, map[string][]string{"allow": {"Monitor", "Old"}, "ask": {"Bash(rm:*)"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "env": {
    "A": "1"
  },
  "permissions": {
    "defaultMode": "auto",
    "allow": [
      "Monitor",
      "Old"
    ],
    "ask": [
      "Bash(rm:*)"
    ]
  },
  "hooks": {}
}
`
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if same, _ := settingsWithPermissions([]byte(`{"a": 1}`), nil); string(same) != `{"a": 1}` {
		t.Fatalf("no rules and no permissions key changed the file: %s", same)
	}
}

func TestSetRootKey(t *testing.T) {
	src := "# top\nmodel = \"x\"\napproval_policy = \"never\" # mine\n\n[tui]\nstatus = [\n  \"a\",\n]\n"
	got, err := setRootKey([]byte(src), "approval_policy", "on-request")
	if err != nil || string(got) != strings.Replace(src, `"never"`, `"on-request"`, 1) {
		t.Fatalf("replace: %v\n%s", err, got)
	}
	got, err = setRootKey([]byte(src), "sandbox_mode", "workspace-write")
	if err != nil || string(got) != strings.Replace(src, "# mine\n", "# mine\nsandbox_mode = \"workspace-write\"\n", 1) {
		t.Fatalf("insert: %v\n%s", err, got)
	}
	got, err = setRootKey([]byte(src), "approval_policy", "")
	if err != nil || strings.Contains(string(got), "approval_policy") || !strings.Contains(string(got), "[tui]") {
		t.Fatalf("remove: %v\n%s", err, got)
	}
	got, err = setRootKey([]byte("[tui]\nx = 1\n"), "sandbox_mode", "read-only")
	if err != nil || string(got) != "sandbox_mode = \"read-only\"\n[tui]\nx = 1\n" {
		t.Fatalf("insert before the first table: %v\n%s", err, got)
	}
}

// A rule reads back as one canonical line that is itself a valid rule, its
// match and not_match examples included.
func TestCodexRuleText(t *testing.T) {
	src := "# c\nprefix_rule(\n  pattern = [\"git\", [\"status\", \"log\"]],\n)\nprefix_rule(pattern=[\"rm\"], decision=\"forbidden\", justification=\"no\", match=[\"rm -rf x\", [\"rm\", \"y\"]], not_match=[\"ls\"])\n"
	want := []string{`prefix_rule(pattern=["git", ["status", "log"]], decision="allow")`,
		`prefix_rule(pattern=["rm"], decision="forbidden", justification="no", match=["rm -rf x", ["rm", "y"]], not_match=["ls"])`}
	got, err := codexRuleTexts("r", []byte(src))
	if err != nil || !eq(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	if again, err := codexRuleTexts("r", []byte(strings.Join(got, "\n"))); err != nil || !eq(again, want) {
		t.Fatalf("canonical lines read back as %q, %v", again, err)
	}
}

// An edit to a rules file cuts and adds rules; comments and the other rules'
// layout stay. A rule made by a loop cannot be cut, so the file is left.
func TestCodexRulesWith(t *testing.T) {
	src := "# mine\nprefix_rule(\n  pattern=[\"git\"],\n)\n# about rm\nprefix_rule(pattern=[\"rm\"], decision=\"forbidden\")"
	git, ls := `prefix_rule(pattern=["git"], decision="allow")`, `prefix_rule(pattern=["ls"], decision="allow")`
	got, err := codexRulesWith("r", []byte(src), []string{git, ls})
	if want := "# mine\nprefix_rule(\n  pattern=[\"git\"],\n)\n# about rm\n" + ls + "\n"; err != nil || string(got) != want {
		t.Fatalf("got %v\n%s", err, got)
	}
	loop := "def f():\n  for c in [\"git\", \"rm\"]:\n    prefix_rule(pattern=[c])\nf()\n"
	if got, err := codexRulesWith("r", []byte(loop), []string{git}); err == nil {
		t.Fatalf("cut a rule out of a loop:\n%s", got)
	}
}

// A local call on the same line as a cut rule is never cut with it.
func TestCodexRulesWithSharedLine(t *testing.T) {
	src := `network_rule(host="a.com", protocol="https", decision="allow"); prefix_rule(pattern=["ls"])` + "\n"
	if got, err := codexRulesWith("r", []byte(src), nil); err == nil {
		t.Fatalf("cut a network_rule:\n%q", got)
	}
}

// A vault made before [vault] home was set, holding only the permission files
// doctor --fix wrote into it, still joins home.
func TestPermissionsEmptyOldVaultJoins(t *testing.T) {
	onA, onB := permPair(t)
	ha := onA()
	writeAllow(t, ha, ".claude", "Monitor")
	permSync(t)
	hb := onB()
	cfg := filepath.Join(hb, ".cfg", "config.toml")
	saved := read(t, cfg)
	os.WriteFile(cfg, nil, 0o644)
	vaultRun(t, "ls")
	os.WriteFile(cfg, []byte(saved), 0o644)
	writeAllow(t, hb, ".claude", "Mine")
	both(t, func() int { return run([]string{"doctor", "--fix"}) })
	permSync(t)
	if got := allowOf(t, hb); !eq(got, []string{"Mine", "Monitor"}) {
		t.Fatalf("allow = %q", got)
	}
}

// permMachine is one machine: its own HOME, config naming home, and vault.
func permMachine(t *testing.T, root, name, bare string) func() string {
	h := filepath.Join(root, name)
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.MkdirAll(filepath.Join(h, ".claude"), 0o755)
	os.MkdirAll(filepath.Join(h, ".codex"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte("[vault]\nhome = \""+bare+"\"\n"), 0o644)
	return func() string {
		t.Setenv("HOME", h)
		t.Setenv("KENNEL_CONFIG_DIR", filepath.Join(h, ".cfg"))
		t.Setenv("XDG_DATA_HOME", "")
		return h
	}
}

// permPair is two machines on one new home, a first.
func permPair(t *testing.T) (onA, onB func() string) {
	root := t.TempDir()
	bare := filepath.Join(root, "home.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", bare).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	old := startSync
	startSync = func() {}
	t.Cleanup(func() { startSync = old })
	return permMachine(t, root, "a", bare), permMachine(t, root, "b", bare)
}

func writeAllow(t *testing.T, h, dir string, rules ...string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": rules}})
	os.MkdirAll(filepath.Join(h, dir), 0o755)
	if err := os.WriteFile(filepath.Join(h, dir, "settings.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func permSync(t *testing.T) {
	t.Helper()
	for range 2 { // the second push sends what the first one's merge committed
		if out, code := vaultRun(t, "sync"); code != 0 {
			t.Fatalf("vault sync exited %d: %s", code, out)
		}
	}
}

func allowOf(t *testing.T, h string) []string { return allowIn(t, h, ".claude") }

func allowIn(t *testing.T, h, dir string) []string {
	t.Helper()
	var s struct {
		Permissions struct{ Allow []string } `json:"permissions"`
	}
	if _, err := readJSON(filepath.Join(h, dir, "settings.json"), &s); err != nil {
		t.Fatal(err)
	}
	return s.Permissions.Allow
}

// Cases 1-4: machine a's rules reach a new machine b through the home,
// joined with b's own; b's hooks stay b's; a removal on b reaches a.
func TestPermissionsSyncTwoMachines(t *testing.T) {
	onA, onB := permPair(t)

	ha := onA()
	os.WriteFile(filepath.Join(ha, ".claude", "settings.json"), []byte(`{"permissions": {"allow": ["Monitor", "Edit(/`+ha+`/work/**)"]}}`), 0o644)
	os.WriteFile(filepath.Join(ha, ".codex", "config.toml"), []byte("approval_policy = \"on-request\"\n"), 0o644)
	os.MkdirAll(filepath.Join(ha, ".codex", "rules"), 0o755)
	os.WriteFile(filepath.Join(ha, ".codex", "rules", "default.rules"), []byte(`prefix_rule(pattern=["git", "status"])`+"\n"), 0o644)
	permSync(t)

	hb := onB()
	os.WriteFile(filepath.Join(hb, ".claude", "settings.json"), []byte(`{"hooks": {"Stop": []}, "permissions": {"allow": ["WebSearch"], "additionalDirectories": ["/b"]}}`), 0o644)
	out, code := both(t, func() int { return run([]string{"doctor", "--fix"}) })
	if !strings.Contains(out, "claude: 3 rule(s) match the vault's permissions/claude.json") || !strings.Contains(out, "codex: 1 rule(s) match") {
		t.Fatalf("doctor --fix on b (exit %d):\n%s", code, out)
	}
	if got := allowOf(t, hb); !eq(got, []string{"WebSearch", "Edit(~/work/**)", "Monitor"}) {
		t.Fatalf("b allow = %q", got)
	}
	settings := read(t, filepath.Join(hb, ".claude", "settings.json"))
	if !strings.Contains(settings, `"Stop"`) || !strings.Contains(settings, `"/b"`) {
		t.Fatalf("b lost its own settings:\n%s", settings)
	}
	if conf := read(t, filepath.Join(hb, ".codex", "config.toml")); conf != "approval_policy = \"on-request\"\n" {
		t.Fatalf("b config.toml = %q", conf)
	}
	if rules := read(t, filepath.Join(hb, ".codex", "rules", "default.rules")); !strings.Contains(rules, `prefix_rule(pattern=["git", "status"], decision="allow")`) {
		t.Fatalf("b default.rules = %q", rules)
	}

	// b drops Monitor; a's next sync drops it too and gains WebSearch.
	var s map[string]any
	json.Unmarshal([]byte(settings), &s)
	s["permissions"].(map[string]any)["allow"] = []string{"Edit(~/work/**)", "WebSearch"}
	b, _ := json.Marshal(s)
	os.WriteFile(filepath.Join(hb, ".claude", "settings.json"), b, 0o644)
	if out, _ := both(t, func() int { return run([]string{"doctor"}) }); !strings.Contains(out, "FAIL  claude: 1 rule(s) removed here are still in the vault's permissions/claude.json") {
		t.Fatalf("doctor on b after the removal:\n%s", out)
	}
	permSync(t)
	onA()
	permSync(t)
	if got := allowOf(t, ha); !eq(got, []string{"Edit(/" + ha + "/work/**)", "WebSearch"}) {
		t.Fatalf("a allow after b's removal = %q", got)
	}
	if out, code := both(t, func() int { return run([]string{"doctor"}) }); !strings.Contains(out, "ok    claude: 2 rule(s) match") {
		t.Fatalf("doctor on a (exit %d):\n%s", code, out)
	}
}

// Two machines that both change their rules before either sees the other's
// push keep both changes: git's conflict on the vault file merges as rules.
func TestPermissionsSyncAtTheSameTime(t *testing.T) {
	onA, onB := permPair(t)
	onA()
	permSync(t)
	onB()
	permSync(t)
	step := func(rulesA, rulesB []string, want ...string) {
		t.Helper()
		ha := onA()
		writeAllow(t, ha, ".claude", rulesA...)
		hb := onB()
		writeAllow(t, hb, ".claude", rulesB...)
		for range 3 { // each vaultRun merges, then commits what the next one pushes
			onA()
			vaultRun(t, "sync")
			onB()
			vaultRun(t, "sync")
		}
		for _, h := range []string{ha, hb} {
			got := allowOf(t, h)
			sort.Strings(got)
			if !eq(got, want) {
				t.Fatalf("%s allow = %q, want %q", filepath.Base(h), got, want)
			}
		}
	}
	step([]string{"A", "Old"}, []string{"B", "Old"}, "A", "B", "Old")
	step([]string{"A", "A2", "B"}, []string{"A", "B", "B2", "Old"}, "A", "A2", "B", "B2")
}

// A settings.json that is gone takes the vault's rules; it removes none.
func TestPermissionsMissingFile(t *testing.T) {
	onA, _ := permPair(t)
	ha := onA()
	writeAllow(t, ha, ".claude", "Monitor")
	permSync(t)
	os.Remove(filepath.Join(ha, ".claude", "settings.json"))
	permSync(t)
	if got := allowOf(t, ha); !eq(got, []string{"Monitor"}) {
		t.Fatalf("allow = %q", got)
	}
}

// A rule that names an absolute path stays on its machine, another machine's
// home included: read there it would be that machine's own ~.
func TestPermissionsAbsolutePathStays(t *testing.T) {
	onA, onB := permPair(t)
	ha := onA()
	hb := onB()
	own := []string{"Bash(" + ha + "/bin/x:*)", "Edit(/" + hb + "/work/**)", "Read(//srv/data/**)", "Bash(cat /etc/hosts)"}
	onA()
	writeAllow(t, ha, ".claude", append(own, "Monitor", "WebFetch(domain:a.com)", "Bash(curl https://a.com/x)")...)
	permSync(t)
	onB()
	writeAllow(t, hb, ".claude", own[0])
	permSync(t)
	if got := allowOf(t, hb); !eq(got, []string{own[0], "Bash(curl https://a.com/x)", "Monitor", "WebFetch(domain:a.com)"}) {
		t.Fatalf("b allow = %q", got)
	}
	onA()
	writeAllow(t, ha, ".claude", own[1:]...)
	permSync(t)
	onB()
	permSync(t)
	if got := allowOf(t, hb); !eq(got, own[:1]) {
		t.Fatalf("b allow after a dropped its rules = %q", got)
	}
}

// A machine moved to a rebuilt vault keeps its rules and adds them to it, also
// when another machine seeded it first.
func TestPermissionsRebuiltVault(t *testing.T) {
	onA, onB := permPair(t)
	ha := onA()
	writeAllow(t, ha, ".claude", "Monitor")
	permSync(t)
	data := filepath.Join(ha, ".local", "share", "kennel")
	bare := filepath.Join(filepath.Dir(ha), "new.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", bare).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	cfg := []byte("[vault]\nhome = \"" + bare + "\"\n")
	hb := onB()
	os.WriteFile(filepath.Join(hb, ".cfg", "config.toml"), cfg, 0o644)
	writeAllow(t, hb, ".claude", "WebSearch")
	permSync(t)
	onA()
	os.WriteFile(filepath.Join(ha, ".cfg", "config.toml"), cfg, 0o644)
	os.RemoveAll(filepath.Join(data, "vault"))
	os.RemoveAll(filepath.Join(data, "vault.git"))
	permSync(t)
	if got := allowOf(t, ha); !eq(got, []string{"Monitor", "WebSearch"}) {
		t.Fatalf("allow = %q", got)
	}
}

// A rule approved while a sync runs is kept: the sync leaves a file that
// changed under it and runs again.
func TestPermissionsFileChangesDuringSync(t *testing.T) {
	onA, onB := permPair(t)
	ha := onA()
	writeAllow(t, ha, ".claude", "New")
	permSync(t)
	hb := onB()
	writeAllow(t, hb, ".claude", "Mine")
	once := false
	startSync = func() {
		if !once {
			once = true
			writeAllow(t, hb, ".claude", "Mine", "JustNow")
		}
	}
	permSync(t)
	if got := allowOf(t, hb); !once || !eq(got, []string{"Mine", "JustNow", "New"}) {
		t.Fatalf("allow = %q", got)
	}
}

// Codex settings and calls kennel does not sync stay as they are, and the
// rest of the file still syncs around them.
func TestPermissionsCodexLocalParts(t *testing.T) {
	onA, onB := permPair(t)
	ha := onA()
	os.WriteFile(filepath.Join(ha, ".codex", "config.toml"), []byte("approval_policy = \"never\"\nsandbox_mode = \"read-only\"\n"), 0o644)
	os.MkdirAll(filepath.Join(ha, ".codex", "rules"), 0o755)
	os.WriteFile(filepath.Join(ha, ".codex", "rules", "default.rules"), []byte(`prefix_rule(pattern=["ls"])`+"\n"), 0o644)
	permSync(t)

	hb := onB()
	conf := "approval_policy = { granular = { rules = true } }\nnotify = [\n  \"a\",\n  [\"b\"],\n]\n"
	net := `network_rule(host="a.com", protocol="https", decision="allow")` + "\n"
	os.WriteFile(filepath.Join(hb, ".codex", "config.toml"), []byte(conf+"[tui]\nx = 1\n"), 0o644)
	os.MkdirAll(filepath.Join(hb, ".codex", "rules"), 0o755)
	os.WriteFile(filepath.Join(hb, ".codex", "rules", "default.rules"), []byte(net), 0o644)
	permSync(t)
	if got, want := read(t, filepath.Join(hb, ".codex", "config.toml")), conf+"sandbox_mode = \"read-only\"\n[tui]\nx = 1\n"; got != want {
		t.Errorf("config.toml = %s", got)
	}
	rules := filepath.Join(hb, ".codex", "rules", "default.rules")
	if got := read(t, rules); got != net+`prefix_rule(pattern=["ls"], decision="allow")`+"\n" {
		t.Errorf("default.rules = %s", got)
	}
	onA()
	os.WriteFile(filepath.Join(ha, ".codex", "rules", "default.rules"), []byte("\n"), 0o644)
	permSync(t)
	onB()
	permSync(t)
	if got := read(t, rules); got != net {
		t.Errorf("default.rules after the removal = %s", got)
	}
}

// A profile with its own settings.json and Codex files syncs with the same
// profile elsewhere and never with the base; one that links them is the base's.
func TestPermissionsSyncProfiles(t *testing.T) {
	onA, onB := permPair(t)
	setup := func(h string) {
		p := filepath.Join(h, ".cfg", "config.toml")
		os.WriteFile(p, []byte(read(t, p)+`
[tools.claude]
base = "~/.claude"
shared = ["settings.json"]
[tools.codex]
base = "~/.codex"
shared = ["config.toml"]
[profiles.work]
claude = { home = "~/.claude-work", shared = [] }
codex = "~/.codex-work"
[profiles.linked]
claude = "~/.claude-linked"
`), 0o644)
		for _, d := range []string{".claude-work", ".codex-work/rules", ".claude-linked"} {
			os.MkdirAll(filepath.Join(h, d), 0o755)
		}
		os.Symlink(filepath.Join(h, ".claude", "settings.json"), filepath.Join(h, ".claude-linked", "settings.json"))
	}
	ha := onA()
	setup(ha)
	writeAllow(t, ha, ".claude", "Base")
	writeAllow(t, ha, ".claude-work", "Work")
	os.WriteFile(filepath.Join(ha, ".codex", "config.toml"), []byte("sandbox_mode = \"read-only\"\n"), 0o644)
	os.WriteFile(filepath.Join(ha, ".codex-work", "rules", "default.rules"), []byte(`prefix_rule(pattern=["gh"])`+"\n"), 0o644)
	permSync(t)

	hb := onB()
	setup(hb)
	writeAllow(t, hb, ".claude")
	both(t, func() int { return run([]string{"doctor", "--fix"}) })
	permSync(t)
	if got := allowIn(t, hb, ".claude"); !eq(got, []string{"Base"}) {
		t.Errorf("b base allow = %q", got)
	}
	if got := allowIn(t, hb, ".claude-work"); !eq(got, []string{"Work"}) {
		t.Errorf("b work allow = %q", got)
	}
	if fi, err := os.Lstat(filepath.Join(hb, ".claude-linked", "settings.json")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the linked profile's settings.json is no longer a link: %v", err)
	}
	if got := read(t, filepath.Join(hb, ".codex-work", "rules", "default.rules")); !strings.Contains(got, `["gh"]`) {
		t.Errorf("b codex work rules = %q", got)
	}
	if _, err := os.Stat(filepath.Join(hb, ".codex", "rules", "default.rules")); err == nil {
		t.Error("the work profile's Codex rule reached b's base home")
	}
}
