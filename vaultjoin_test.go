package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// joinWorld is a bare home repository and machines that each have their own
// HOME, config and vault, so a link made on one is never seen by another.
type joinWorld struct {
	t          *testing.T
	root, bare string
}

func newJoinWorld(t *testing.T) *joinWorld {
	t.Helper()
	w := &joinWorld{t: t, root: t.TempDir()}
	w.bare = filepath.Join(w.root, "home.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", w.bare).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	old := startSync
	startSync = func() {}
	t.Cleanup(func() { startSync = old })
	return w
}

// on switches the process to machine m and returns its HOME.
func (w *joinWorld) on(m string) string {
	h := filepath.Join(w.root, m)
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	w.t.Setenv("HOME", h)
	w.t.Setenv("KENNEL_CONFIG_DIR", filepath.Join(h, ".cfg"))
	w.t.Setenv("XDG_DATA_HOME", "")
	w.t.Setenv("KENNEL_HARNESS", "")
	return h
}

func (w *joinWorld) config(m, body string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.root, m, ".cfg", "config.toml"), []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// run runs one vault command and returns what it printed on stdout and stderr.
func (w *joinWorld) run(want int, args ...string) string {
	w.t.Helper()
	var out string
	var code int
	errOut, _ := capture(w.t, &os.Stderr, func() int { out, code = vaultRun(w.t, args...); return code })
	out += errOut
	if code != want {
		w.t.Fatalf("vault %v exited %d, want %d: %s", args, code, want, out)
	}
	return out
}

func put(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// seed puts skills grill-me and same and hook guard.sh on home from machine a.
func (w *joinWorld) seed() {
	w.t.Helper()
	h := w.on("a")
	w.config("a", vaultConfig+"\n[vault]\nhome = \""+w.bare+"\"\n")
	put(w.t, filepath.Join(h, "src", "grill-me", "SKILL.md"), "home's grill-me\n", 0o644)
	put(w.t, filepath.Join(h, "src", "same", "SKILL.md"), "same\n", 0o644)
	put(w.t, filepath.Join(h, "src", "guard.sh"), "#!/bin/sh\nexit 0\n", 0o755)
	w.run(0, "add", filepath.Join(h, "src", "grill-me"))
	w.run(0, "add", filepath.Join(h, "src", "same"))
	w.run(0, "add", filepath.Join(h, "src", "guard.sh"), "--kind", "hook")
	w.run(0, "sync")
}

func TestVaultJoinLinksNothing(t *testing.T) {
	w := newJoinWorld(t)
	w.seed()

	h := w.on("b")
	w.config("b", vaultConfig)
	claude := filepath.Join(h, ".claude")
	put(t, filepath.Join(claude, "skills", "grill-me", "SKILL.md"), "this machine's grill-me\n", 0o644)
	put(t, filepath.Join(claude, "skills", "same", "SKILL.md"), "same\n", 0o644)
	put(t, filepath.Join(claude, "skills", "local", "SKILL.md"), "local\n", 0o644)
	before := snapshot(t, claude)

	out := w.run(0, "join", w.bare)
	if !strings.Contains(out, "Joined "+tilde(w.bare)+": 3 items") || !strings.Contains(out, "none linked") {
		t.Fatalf("join said:\n%s", out)
	}
	vdir := filepath.Join(h, ".local", "share", "kennel", "vault")
	if b, _ := os.ReadFile(filepath.Join(vdir, "skills", "grill-me", "SKILL.md")); string(b) != "home's grill-me\n" {
		t.Fatalf("vault grill-me = %q", b)
	}
	if !equalMaps(before, snapshot(t, claude)) {
		t.Fatal("join changed ~/.claude")
	}
	cfg, _ := os.ReadFile(filepath.Join(h, ".cfg", "config.toml"))
	if !strings.HasPrefix(string(cfg), vaultConfig) || !strings.HasSuffix(string(cfg), "[vault]\nhome = \""+tilde(w.bare)+"\"\n") {
		t.Fatalf("config after join:\n%s", cfg)
	}
	ls := w.run(0, "ls")
	for _, want := range []string{"skills/grill-me  not linked\n", "hooks/guard.sh  not linked\n"} {
		if !strings.Contains(ls, want) {
			t.Fatalf("ls lacks %q:\n%s", want, ls)
		}
	}

	// A sync after join still leaves every entry that is not a link alone.
	w.run(0, "sync")
	if !equalMaps(before, snapshot(t, claude)) {
		t.Fatal("sync changed ~/.claude")
	}
	// A second join with the same home changes nothing and succeeds.
	w.run(0, "join", w.bare)
	if again, _ := os.ReadFile(filepath.Join(h, ".cfg", "config.toml")); string(again) != string(cfg) {
		t.Fatalf("second join rewrote config:\n%s", again)
	}

	// Case 2: a real folder with different bytes is a per-machine variant.
	out = w.run(1, "install", "grill-me", "claude")
	if !strings.Contains(out, "differs from the vault's skills/grill-me") || !strings.Contains(out, "grill-me/SKILL.md") || !strings.Contains(out, "nothing was moved") {
		t.Fatalf("install over a variant said: %s", out)
	}
	if !equalMaps(before, snapshot(t, claude)) {
		t.Fatal("a refused install changed ~/.claude")
	}

	// An original with the vault's bytes goes to the Trash behind the link.
	out = w.run(0, "install", "same", "claude")
	if got, _ := os.Readlink(filepath.Join(claude, "skills", "same")); got != filepath.Join(vdir, "skills", "same") {
		t.Fatalf("same links to %q", got)
	}
	if b, err := os.ReadFile(filepath.Join(h, ".Trash", "same", "SKILL.md")); err != nil || string(b) != "same\n" {
		t.Fatalf("the original is not in the Trash: %v %q\n%s", err, b, out)
	}
}

func TestVaultJoinRefuses(t *testing.T) {
	w := newJoinWorld(t)
	w.seed()

	// A vault with its own history never merges with home's.
	h := w.on("b")
	w.config("b", vaultConfig)
	put(t, filepath.Join(h, "src", "mine", "SKILL.md"), "mine\n", 0o644)
	w.run(0, "add", filepath.Join(h, "src", "mine"))
	cfgPath := filepath.Join(h, ".cfg", "config.toml")
	if out := w.run(1, "join", w.bare); !strings.Contains(out, "share no history") || !strings.Contains(out, "unchanged") {
		t.Fatalf("join of an unrelated vault said: %s", out)
	}
	if b, _ := os.ReadFile(cfgPath); string(b) != vaultConfig {
		t.Fatalf("a refused join changed config:\n%s", b)
	}

	// A config naming another home is never overwritten.
	w.on("c")
	other := vaultConfig + "\n[vault]\nhome = \"/elsewhere/home.git\" # the old one\n"
	w.config("c", other)
	if out := w.run(1, "join", w.bare); !strings.Contains(out, "already names [vault] home /elsewhere/home.git") {
		t.Fatalf("join over another home said: %s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(w.root, "c", ".cfg", "config.toml")); string(b) != other {
		t.Fatalf("join over another home changed config:\n%s", b)
	}

	// An unreachable home leaves no config behind.
	w.on("d")
	if out := w.run(1, "join", filepath.Join(w.root, "missing.git")); !strings.Contains(out, "unchanged") {
		t.Fatalf("join of a missing home said: %s", out)
	}
	if _, err := os.Stat(filepath.Join(w.root, "d", ".cfg", "config.toml")); err == nil {
		t.Fatal("a failed join wrote a config")
	}

	// A machine with no config gets one holding only [vault] home.
	w.on("e")
	w.run(0, "join", w.bare)
	if b, _ := os.ReadFile(filepath.Join(w.root, "e", ".cfg", "config.toml")); string(b) != "[vault]\nhome = \""+tilde(w.bare)+"\"\n" {
		t.Fatalf("config written on a machine without one:\n%s", b)
	}
}

func TestVaultInstallHookPerMachine(t *testing.T) {
	w := newJoinWorld(t)
	w.seed()
	ha := filepath.Join(w.root, "a")
	w.run(0, "install", "hooks/guard.sh", "claude")
	hookA := filepath.Join(ha, ".claude", "hooks", "guard.sh")
	if got, _ := os.Readlink(hookA); got != filepath.Join(ha, ".local", "share", "kennel", "vault", "hooks", "guard.sh") {
		t.Fatalf("a's hook links to %q", got)
	}
	if out := w.run(1, "rm", "hooks/guard.sh"); !strings.Contains(out, "still linked") {
		t.Fatalf("rm of a linked hook said: %s", out)
	}
	w.run(0, "sync")

	// Case 3: machine b never installed it, so a sync links nothing there.
	hb := w.on("b")
	w.config("b", vaultConfig)
	w.run(0, "join", w.bare)
	w.run(0, "sync")
	if _, err := os.Lstat(filepath.Join(hb, ".claude", "hooks", "guard.sh")); err == nil {
		t.Fatal("b has a's hook without installing it")
	}
	if out := w.run(1, "install", "hooks/guard.sh", "codex"); !strings.Contains(out, "hook in codex: generates: ") {
		t.Fatalf("hook install into codex said: %s", out)
	}

	// Case 4: a project gets its own links, and ls names the project.
	proj := filepath.Join(hb, "Projects", "foo")
	os.MkdirAll(proj, 0o755)
	w.run(0, "install", "hooks/guard.sh", "claude", "--project", proj)
	w.run(0, "install", "grill-me", "claude", "--project", proj)
	for _, p := range []string{filepath.Join(proj, ".claude", "hooks", "guard.sh"), filepath.Join(proj, ".claude", "skills", "grill-me")} {
		if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is not a link: %v", p, err)
		}
	}

	// Case 5: ls says which items this machine links, and where.
	js := w.run(0, "ls", "--json")
	var l vaultList
	if err := json.Unmarshal([]byte(js), &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Hooks) != 1 || len(l.Hooks[0].Links) != 1 {
		t.Fatalf("hooks in ls: %+v", l.Hooks)
	}
	lk := l.Hooks[0].Links[0]
	if lk.Scope != "project" || lk.Project != proj || strings.Join(lk.Harnesses, ",") != "claude" {
		t.Fatalf("hook link = %+v", lk)
	}
	for _, it := range l.Skills {
		if it.Name == "same" && (it.Links == nil || len(it.Links) != 0) {
			t.Fatalf("an unlinked skill lists %v", it.Links)
		}
	}
	for _, it := range l.Snippets {
		if it.Links != nil {
			t.Fatalf("a snippet lists links: %+v", it)
		}
	}
	text := w.run(0, "ls")
	if !strings.Contains(text, "hooks/guard.sh  linked:\n    ~/Projects/foo/.claude/hooks/guard.sh  (claude, project ~/Projects/foo)\n") {
		t.Fatalf("ls text:\n%s", text)
	}
}

func TestSetVaultHome(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"", "[vault]\nhome = \"~/h.git\"\n"},
		{"[tools.claude]\nbase = \"~/.claude\"\n", "[tools.claude]\nbase = \"~/.claude\"\n\n[vault]\nhome = \"~/h.git\"\n"},
		{"[vault]\nhome = \"\" # set by join\n\n[x]\n", "[vault]\nhome = \"~/h.git\" # set by join\n\n[x]\n"},
		{"[vault]\r\n# a note\r\n", "[vault]\r\nhome = \"~/h.git\"\r\n# a note\r\n"},
	} {
		got, err := setVaultHome([]byte(c.src), "~/h.git")
		if err != nil || string(got) != c.want {
			t.Errorf("setVaultHome(%q) = %q, %v; want %q", c.src, got, err, c.want)
		}
	}
	if _, err := setVaultHome([]byte("vault.home = \"x\"\n"), "~/h.git"); err == nil {
		t.Error("a dotted vault.home key was edited")
	}
}

func TestHomeArg(t *testing.T) {
	t.Setenv("HOME", "/Users/x")
	for in, want := range map[string]string{
		"ssh://box/home.git":     "ssh://box/home.git",
		"agent:~/vault/home.git": "agent:~/vault/home.git",
		"~/vault/home.git":       "~/vault/home.git",
		"/srv/home.git":          "/srv/home.git",
	} {
		if got, err := homeArg(in); err != nil || got != want {
			t.Errorf("homeArg(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if got, _ := homeArg("rel/home.git"); !strings.HasPrefix(got, "/") && !strings.HasPrefix(got, "~/") {
		t.Errorf("a relative home stayed relative: %q", got)
	}
}
