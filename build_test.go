package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildSandbox makes a vault holding snippets a and b and the recipe agent,
// and a config building ~/.claude/CLAUDE.md from it. It returns HOME, the
// vault folder and the output path.
func buildSandbox(t *testing.T, recipe string) (h, vdir, out string) {
	t.Helper()
	h = vaultSandbox(t)
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(vaultConfig+"\n[builds]\n\"~/.claude/CLAUDE.md\" = \"recipes/agent.md\"\n"), 0o644)
	src := filepath.Join(h, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "a.md"), []byte("## A\n\nalpha\n"), 0o644)
	os.WriteFile(filepath.Join(src, "b.md"), []byte("## B\nbeta"), 0o644) // no final newline
	os.WriteFile(filepath.Join(src, "agent.md"), []byte(recipe), 0o644)
	for _, args := range [][]string{{"add", filepath.Join(src, "a.md")}, {"add", filepath.Join(src, "b.md")}, {"add", filepath.Join(src, "agent.md"), "--kind", "recipe"}} {
		if o, code := vaultRun(t, args...); code != 0 {
			t.Fatalf("vault %v exited %d: %s", args, code, o)
		}
	}
	return h, filepath.Join(h, ".local", "share", "kennel", "vault"), filepath.Join(h, ".claude", "CLAUDE.md")
}

// buildRun runs kennel build and returns its stdout and stderr together.
func buildRun(t *testing.T) (string, int) {
	t.Helper()
	return both(t, func() int { return run([]string{"build"}) })
}

func both(t *testing.T, f func() int) (string, int) {
	t.Helper()
	var out string
	errs, code := capture(t, &os.Stderr, func() int {
		var c int
		out, c = quiet(t, f)
		return c
	})
	return out + errs, code
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const agentRecipe = "# agent\nThis is agent.\nSee @~/notes.md\n@snippets/a.md\n  @snippets/b.md\nTail text.\n"

// A recipe renders its text lines as written and each @ line as the
// snippet, every part under its marker; a second run changes nothing.
func TestBuildRenders(t *testing.T) {
	_, _, out := buildSandbox(t, agentRecipe)
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "wrote ~/.claude/CLAUDE.md from recipes/agent.md") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	got := read(t, out)
	m := func(src, text string) string {
		return "<!-- kennel: " + src + " sha256:" + shortHash(text) + " -->\n" + text
	}
	body := m("recipes/agent.md", "# agent\nThis is agent.\nSee @~/notes.md\n") +
		m("snippets/a.md", "## A\n\nalpha\n") +
		m("snippets/b.md", "## B\nbeta\n") +
		m("recipes/agent.md", "Tail text.\n")
	if want := buildHeader("recipes/agent.md", shortHash(recipeForm(agentRecipe)), body) + body; got != want {
		t.Fatalf("built file:\n%s\nwant:\n%s", got, want)
	}
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "is current") {
		t.Fatalf("second build exited %d: %s", code, o)
	}
}

// An edit to a snippet's part and to the recipe's own text goes back to
// each source with one commit; the recipe keeps its @ lines; the rebuilt
// file is current.
func TestBuildWritesEditsBack(t *testing.T) {
	_, vdir, out := buildSandbox(t, agentRecipe)
	buildRun(t)
	text := read(t, out)
	text = strings.Replace(text, "alpha\n", "alpha, edited\n", 1)
	text = strings.Replace(text, "Tail text.\n", "Tail text, edited.\n", 1)
	os.WriteFile(out, []byte(text), 0o644)

	o, code := buildRun(t)
	if code != 0 || !strings.Contains(o, "back to recipes/agent.md, snippets/a.md") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	if got := read(t, filepath.Join(vdir, "snippets", "a.md")); got != "## A\n\nalpha, edited\n" {
		t.Fatalf("snippet a = %q", got)
	}
	if got := read(t, filepath.Join(vdir, "recipes", "agent.md")); got != "# agent\nThis is agent.\nSee @~/notes.md\n@snippets/a.md\n@snippets/b.md\nTail text, edited.\n" {
		t.Fatalf("recipe = %q", got)
	}
	if got := read(t, filepath.Join(vdir, "snippets", "b.md")); got != "## B\nbeta" {
		t.Fatalf("snippet b, unedited, was rewritten: %q", got)
	}
	if l := vaultLogLines(t, "snippets/a.md"); !strings.Contains(l[0], "write back edits from ~/.claude/CLAUDE.md") {
		t.Fatalf("snippet a's last commit: %q", l[0])
	}
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "is current") {
		t.Fatalf("build after write-back exited %d: %s", code, o)
	}
}

// A snippet included twice whose two parts were edited to different texts
// has no one text: the build fails and writes nothing anywhere.
func TestBuildRefusesConflictingParts(t *testing.T) {
	_, vdir, out := buildSandbox(t, "@snippets/a.md\nmid\n@snippets/a.md\n")
	buildRun(t)
	text := read(t, out)
	text = strings.Replace(text, "alpha\n", "first\n", 1)
	text = strings.Replace(text, "alpha\n", "second\n", 1)
	os.WriteFile(out, []byte(text), 0o644)
	if o, code := buildRun(t); code != 1 || !strings.Contains(o, "snippets/a.md appears twice, edited to different texts") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	if got := read(t, out); got != text {
		t.Fatal("the edited build was overwritten")
	}
	if got := read(t, filepath.Join(vdir, "snippets", "a.md")); got != "## A\n\nalpha\n" {
		t.Fatalf("snippet a = %q", got)
	}
}

// A file kennel did not build goes to the Trash before the build is
// written; doctor --fix and the after-sync build leave it in place.
func TestBuildTrashesHandWrittenFile(t *testing.T) {
	h, _, out := buildSandbox(t, agentRecipe)
	os.MkdirAll(filepath.Dir(out), 0o755)
	os.WriteFile(out, []byte("hand written\n"), 0o644)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if r := vaultAt().runBuild(out, cfg.Builds[out], false); r.Problem == "" || read(t, out) != "hand written\n" {
		t.Fatalf("a build without trashForeign replaced the file: %+v", r)
	}
	o, code := buildRun(t)
	if code != 0 || !strings.Contains(o, "moved ~/.claude/CLAUDE.md to ~/.Trash/") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	if got := read(t, filepath.Join(h, ".Trash", "CLAUDE.md")); got != "hand written\n" {
		t.Fatalf("trashed copy = %q", got)
	}
	if _, ok, err := parseBuild(read(t, out)); !ok || err != nil {
		t.Fatal("the output is not a build")
	}
}

// A missing snippet or a bad @ line fails the build and leaves the output
// as it was.
func TestBuildRefusesBadRecipe(t *testing.T) {
	for _, c := range []struct{ recipe, msg string }{
		{"x\n@snippets/gone.md\n", "the vault has no snippets/gone.md"},
	} {
		t.Run(c.msg, func(t *testing.T) {
			_, _, out := buildSandbox(t, c.recipe)
			if o, code := buildRun(t); code != 1 || !strings.Contains(o, c.msg) {
				t.Fatalf("build exited %d: %s", code, o)
			}
			if _, err := os.Stat(out); err == nil {
				t.Fatal("a failed build wrote the output")
			}
		})
	}
}

// doctor names each build's state; vault rm refuses a snippet a recipe
// includes and a recipe [builds] names.
func TestBuildDoctorAndRm(t *testing.T) {
	h, _, out := buildSandbox(t, agentRecipe)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	check := func() doctorCheck {
		r := &doctorReport{}
		r.section("Builds")
		doctorBuilds(cfg, r)
		return r.Sections[0].Checks[0]
	}
	if c := check(); c.OK || !strings.Contains(c.Text, "is missing") {
		t.Fatalf("before build: %+v", c)
	}
	buildRun(t)
	if c := check(); !c.OK {
		t.Fatalf("after build: %+v", c)
	}
	os.WriteFile(out, []byte(read(t, out)+"more\n"), 0o644)
	if c := check(); c.OK || !strings.Contains(c.Text, "was edited") {
		t.Fatalf("after edit: %+v", c)
	}
	for _, l := range []string{"a.md", "agent.md"} {
		os.Remove(filepath.Join(h, "src", l)) // the links vault add left
	}
	for _, item := range []string{"snippets/a.md", "recipes/agent.md"} {
		if o, code := both(t, func() int { return run([]string{"vault", "rm", item}) }); code != 1 || !strings.Contains(o, "still used by") {
			t.Fatalf("vault rm %s exited %d: %s", item, code, o)
		}
	}
}

// A part this machine left alone never overwrites the vault: a snippet
// another machine changed since the build keeps that change while this
// machine's edit to another part goes back. A source changed on both sides
// fails the build and writes nothing.
func TestBuildWriteBackKeepsOtherMachinesChanges(t *testing.T) {
	_, vdir, out := buildSandbox(t, agentRecipe)
	buildRun(t)
	b := filepath.Join(vdir, "snippets", "b.md")
	os.WriteFile(b, []byte("## B\nbeta from the other machine\n"), 0o644)
	os.WriteFile(out, []byte(strings.Replace(read(t, out), "alpha\n", "alpha, edited\n", 1)), 0o644)
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "back to snippets/a.md") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	if got := read(t, b); got != "## B\nbeta from the other machine\n" {
		t.Fatalf("the other machine's change to b was reverted: %q", got)
	}
	if !strings.Contains(read(t, out), "beta from the other machine") {
		t.Fatal("the rebuilt file lacks the other machine's change")
	}

	os.WriteFile(b, []byte("## B\nthird text\n"), 0o644)
	edited := strings.Replace(read(t, out), "beta from the other machine\n", "beta, here\n", 1)
	os.WriteFile(out, []byte(edited), 0o644)
	if o, code := buildRun(t); code != 1 || !strings.Contains(o, "snippets/b.md changed both here and in the vault") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	if read(t, b) != "## B\nthird text\n" || read(t, out) != edited {
		t.Fatal("a two-sided change wrote something")
	}
}

// A link at the output path is refused, never replaced.
func TestBuildRefusesLinkOutput(t *testing.T) {
	h, _, out := buildSandbox(t, agentRecipe)
	target := filepath.Join(h, "elsewhere.md")
	os.WriteFile(target, []byte("shared\n"), 0o644)
	os.MkdirAll(filepath.Dir(out), 0o755)
	os.Symlink(target, out)
	if o, code := buildRun(t); code != 1 || !strings.Contains(o, "is a link") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	if got, _ := os.Readlink(out); got != target || read(t, target) != "shared\n" {
		t.Fatal("the link or its target changed")
	}
}

// The vault edit hook writes an agent's edit to a built file back to the
// snippet and leaves the file as the agent wrote it.
func TestBuildVaultHookWritesBack(t *testing.T) {
	_, vdir, out := buildSandbox(t, agentRecipe)
	buildRun(t)
	edited := strings.Replace(read(t, out), "alpha\n", "alpha, by an agent\n", 1)
	os.WriteFile(out, []byte(edited), 0o644)
	payload := `{"session_id":"s1","tool_input":{"file_path":"` + out + `"}}`
	r, w, _ := os.Pipe()
	w.WriteString(payload)
	w.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	if o, code := both(t, func() int { return run([]string{"vault", "hook"}) }); code != 0 {
		t.Fatalf("hook exited %d: %s", code, o)
	}
	if got := read(t, filepath.Join(vdir, "snippets", "a.md")); got != "## A\n\nalpha, by an agent\n" {
		t.Fatalf("snippet a = %q", got)
	}
	if read(t, out) != edited {
		t.Fatal("the hook rewrote the file the agent is editing")
	}
	if o, code := buildRun(t); code != 0 || strings.Contains(o, "back to") || !strings.Contains(o, "wrote ~/.claude/CLAUDE.md") {
		t.Fatalf("build after the hook exited %d: %s", code, o)
	}
}

// vault ls lists a recipe with the file it builds here; compat sends a
// recipe through the guidance row, which vault install refuses.
func TestBuildVaultLs(t *testing.T) {
	buildSandbox(t, agentRecipe)
	if o, code := vaultRun(t, "ls"); code != 0 || !strings.Contains(o, "recipes/agent.md  builds ~/.claude/CLAUDE.md") {
		t.Fatalf("vault ls exited %d: %s", code, o)
	}
	if o, code := vaultRun(t, "install", "recipes/agent.md", "claude"); code != 1 {
		t.Fatalf("vault install of a recipe exited %d: %s", code, o)
	}
}

// Two edits to one part, each written back by the hook before the file is
// rebuilt, both reach the vault; so does a recipe-text edit when the recipe
// file has no final newline.
func TestBuildRepeatedEditsAndRecipeWithoutNewline(t *testing.T) {
	_, vdir, out := buildSandbox(t, strings.TrimSuffix(agentRecipe, "\n"))
	buildRun(t)
	hook := func() {
		t.Helper()
		r, w, _ := os.Pipe()
		w.WriteString(`{"session_id":"s1","tool_input":{"file_path":"` + out + `"}}`)
		w.Close()
		old := os.Stdin
		os.Stdin = r
		defer func() { os.Stdin = old }()
		if o, code := both(t, func() int { return run([]string{"vault", "hook"}) }); code != 0 {
			t.Fatalf("hook exited %d: %s", code, o)
		}
	}
	for _, edit := range [][2]string{{"alpha\n", "alpha two\n"}, {"alpha two\n", "alpha three\n"}, {"Tail text.\n", "Tail edited.\n"}} {
		os.WriteFile(out, []byte(strings.Replace(read(t, out), edit[0], edit[1], 1)), 0o644)
		hook()
	}
	if got := read(t, filepath.Join(vdir, "snippets", "a.md")); got != "## A\n\nalpha three\n" {
		t.Fatalf("snippet a = %q", got)
	}
	if got := read(t, filepath.Join(vdir, "recipes", "agent.md")); !strings.HasSuffix(got, "Tail edited.\n") {
		t.Fatalf("recipe = %q", got)
	}
	if o, code := buildRun(t); code != 0 {
		t.Fatalf("build exited %d: %s", code, o)
	}
}

// Deleting a snippet's whole part from the built file drops its @ line from
// the recipe; the snippet itself stays in the vault.
func TestBuildRemovedPartLeavesRecipe(t *testing.T) {
	_, vdir, out := buildSandbox(t, agentRecipe)
	buildRun(t)
	text := read(t, out)
	start := strings.Index(text, "<!-- kennel: snippets/b.md")
	end := strings.Index(text[start:], "beta\n") + start + len("beta\n")
	os.WriteFile(out, []byte(text[:start]+text[end:]), 0o644)
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "back to recipes/agent.md") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	if got := read(t, filepath.Join(vdir, "recipes", "agent.md")); strings.Contains(got, "snippets/b.md") || !strings.Contains(got, "@snippets/a.md\n") {
		t.Fatalf("recipe = %q", got)
	}
	if _, err := os.Stat(filepath.Join(vdir, "snippets", "b.md")); err != nil {
		t.Fatal("the snippet left the vault")
	}
}
