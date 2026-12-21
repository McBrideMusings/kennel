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

// The built file is the recipe's text lines and each snippet, nothing else;
// a second run changes nothing. With marks, each part sits under a source line.
func TestBuildRendersPlainText(t *testing.T) {
	_, _, out := buildSandbox(t, agentRecipe)
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "wrote ~/.claude/CLAUDE.md from recipes/agent.md") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	want := "# agent\nThis is agent.\nSee @~/notes.md\n## A\n\nalpha\n## B\nbeta\nTail text.\n"
	if got := read(t, out); got != want {
		t.Fatalf("built file:\n%s\nwant:\n%s", got, want)
	}
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "is current") {
		t.Fatalf("second build exited %d: %s", code, o)
	}
}

func TestBuildMarks(t *testing.T) {
	h, _, out := buildSandbox(t, agentRecipe)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(vaultConfig+"\n[builds]\n\"~/.claude/CLAUDE.md\" = { recipe = \"recipes/agent.md\", marks = true }\n"), 0o644)
	if o, code := buildRun(t); code != 0 {
		t.Fatalf("build exited %d: %s", code, o)
	}
	got := read(t, out)
	if !strings.HasPrefix(got, "<!-- kennel: recipes/agent.md -->\n# agent\n") || !strings.Contains(got, "<!-- kennel: snippets/b.md -->\n## B\nbeta\n") {
		t.Fatalf("built file:\n%s", got)
	}
}

// A vault change makes the build stale and a rebuild writes it; a file
// edited by hand, or written by something else, goes to the Trash first, and
// doctor --fix and the after-sync build leave it in place.
func TestBuildTrashesEditedAndForeignFiles(t *testing.T) {
	h, vdir, out := buildSandbox(t, agentRecipe)
	buildRun(t)
	os.WriteFile(filepath.Join(vdir, "snippets", "a.md"), []byte("## A\n\nalpha two\n"), 0o644)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if r := vaultAt().checkBuild(out, cfg.Builds[out], false); r.State != "stale" {
		t.Fatalf("after a vault change: %+v", r)
	}
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "wrote ~/.claude/CLAUDE.md") || strings.Contains(o, "moved") {
		t.Fatalf("rebuild exited %d: %s", code, o)
	}

	os.WriteFile(out, []byte(read(t, out)+"a hand edit\n"), 0o644)
	if r := vaultAt().runBuild(out, cfg.Builds[out], false, false); r.Problem == "" || !strings.Contains(read(t, out), "a hand edit") {
		t.Fatalf("a build without trashForeign replaced the edited file: %+v", r)
	}
	o, code := buildRun(t)
	if code != 0 || !strings.Contains(o, "moved ~/.claude/CLAUDE.md to ~/.Trash/") {
		t.Fatalf("build exited %d: %s", code, o)
	}
	if got := read(t, filepath.Join(h, ".Trash", "CLAUDE.md")); !strings.Contains(got, "a hand edit") {
		t.Fatalf("trashed copy = %q", got)
	}
	if strings.Contains(read(t, out), "a hand edit") {
		t.Fatal("the edit survived the build")
	}

	os.WriteFile(out, []byte("hand written\n"), 0o644)
	if o, code := buildRun(t); code != 0 || !strings.Contains(o, "moved") {
		t.Fatalf("build over a foreign file exited %d: %s", code, o)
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
	if c := check(); c.OK || !strings.Contains(c.Text, "was edited since") {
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
