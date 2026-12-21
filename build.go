package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// A build is one real file, such as ~/.claude/CLAUDE.md, that kennel writes
// from a vault recipe. config.toml's [builds] maps the file to its recipe:
//
//	[builds]
//	"~/.claude/CLAUDE.md" = "recipes/agent.md"
//
// A recipe line that is exactly @snippets/<name>.md becomes that snippet's
// text; every other line, a Claude Code @path import included, is copied as
// written. The built file is the parts' text and nothing else, so it reads as
// an authored file. kennel keeps the hash of each file it wrote in a state
// file, which tells a file it wrote from one edited by hand or written by
// something else: a build never overwrites those, it moves them to the Trash
// first. An entry may be { recipe = "...", marks = true }, which puts a
// <!-- kennel: <source> --> line above each part.

const (
	partPrefix = "<!-- kennel: "
	partSuffix = " -->"
)

// buildPart is one stretch of a built file and the vault file it came from.
type buildPart struct {
	Source string // recipes/<name>.md or snippets/<name>.md
	Text   string // whole lines, each ending in \n
}

// shortHash is the 12-hex-digit sha256 prefix markers carry.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// validRecipe reports whether item names a recipe: recipes/<name>.md.
func validRecipe(item string) bool {
	name, ok := strings.CutPrefix(item, "recipes/")
	return ok && strings.HasSuffix(name, ".md") && validName(strings.TrimSuffix(name, ".md"))
}

// includeOf returns the snippet a recipe line includes: the line is exactly
// @snippets/<name>.md, spaces around it allowed. Any other line is text.
func includeOf(line string) string {
	item, ok := strings.CutPrefix(strings.TrimSpace(line), "@")
	if !ok {
		return ""
	}
	name, ok := strings.CutPrefix(item, "snippets/")
	if !ok || !strings.HasSuffix(name, ".md") || !validName(strings.TrimSuffix(name, ".md")) {
		return ""
	}
	return item
}

// lines splits text into whole lines, giving a last line without one its \n.
func lines(text string) []string {
	if text == "" {
		return nil
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	ls := strings.SplitAfter(text, "\n")
	return ls[:len(ls)-1] // SplitAfter leaves "" after the last \n
}

// wholeLines is text as a build holds it: every line ending in \n.
func wholeLines(text string) string { return strings.Join(lines(text), "") }

// readVaultFile reads one file under the vault folder.
func (v *vault) readVaultFile(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(v.dir, rel))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("the vault has no %s", rel)
	}
	return string(b), err
}

// buildParts expands a recipe into its parts, in order, and returns the
// recipe's own text.
func (v *vault) buildParts(recipe string) ([]buildPart, string, error) {
	text, err := v.readVaultFile(recipe)
	if err != nil {
		return nil, "", err
	}
	var parts []buildPart
	var own strings.Builder
	flush := func() {
		if own.Len() > 0 {
			parts = append(parts, buildPart{Source: recipe, Text: own.String()})
			own.Reset()
		}
	}
	for _, l := range lines(text) {
		inc := includeOf(l)
		if inc == "" {
			own.WriteString(l)
			continue
		}
		flush()
		s, err := v.readVaultFile(inc)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %v", recipe, err)
		}
		parts = append(parts, buildPart{Source: inc, Text: wholeLines(s)})
	}
	flush()
	return parts, text, nil
}

// renderBuild writes parts as a built file; with marks, each part sits under
// a line naming its source.
func renderBuild(parts []buildPart, marks bool) string {
	var body strings.Builder
	for _, p := range parts {
		if marks {
			body.WriteString(partPrefix + p.Source + partSuffix + "\n")
		}
		body.WriteString(p.Text)
	}
	return body.String()
}

// buildResult is what one build did, for its printed line and doctor.
type buildResult struct {
	Output  string `json:"output"`
	Recipe  string `json:"recipe"`
	State   string `json:"state"` // current, wrote, missing, stale, foreign, error
	Trashed string `json:"trashed,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// checkBuild reads one build's state without writing anything. A file that is
// not what the recipe renders and not what kennel last wrote there is
// foreign: edited by hand or written by something else.
func (v *vault) checkBuild(out, recipe string, marks bool) buildResult {
	r := buildResult{Output: out, Recipe: recipe}
	fail := func(format string, a ...any) buildResult {
		r.State, r.Problem = "error", fmt.Sprintf(format, a...)
		return r
	}
	fi, err := os.Lstat(out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.State = "missing"
		return r
	case err != nil:
		return fail("%v", err)
	case fi.Mode()&fs.ModeSymlink != 0:
		return fail("is a link; a build writes a real file, so remove the link or take it out of [builds]")
	case !fi.Mode().IsRegular():
		return fail("is not a file")
	}
	cur, err := os.ReadFile(out)
	if err != nil {
		return fail("%v", err)
	}
	parts, _, err := v.buildParts(recipe)
	if err != nil {
		return fail("%v", err)
	}
	switch {
	case renderBuild(parts, marks) == string(cur):
		r.State = "current"
	case builtHashes()[out] == shortHash(string(cur)):
		r.State = "stale"
	default:
		r.State = "foreign"
	}
	return r
}

// runBuild brings one output up to date: it moves a file kennel did not
// write, or that was edited since, to the Trash when trashForeign is set,
// then writes the output from the recipe.
func (v *vault) runBuild(out, recipe string, marks, trashForeign bool) buildResult {
	r := v.checkBuild(out, recipe, marks)
	switch r.State {
	case "error":
		return r
	case "current":
		recordBuilt(out, string(mustRead(out)))
		return r
	case "foreign":
		if !trashForeign {
			r.Problem = "was not written by `kennel build`, or was edited since; `kennel build` moves it to the Trash and writes it from the recipe"
			return r
		}
		t, err := trash(out)
		if err != nil {
			r.State, r.Problem = "error", err.Error()
			return r
		}
		r.Trashed = t
		logf("build: moved %s to %s", out, t)
	}
	parts, _, err := v.buildParts(recipe)
	if err != nil {
		r.State, r.Problem = "error", err.Error()
		return r
	}
	built := renderBuild(parts, marks)
	if err := writeFileAtomic(out, []byte(built)); err != nil {
		r.State, r.Problem = "error", err.Error()
		return r
	}
	recordBuilt(out, built)
	logf("build: wrote %s from %s", out, recipe)
	r.State = "wrote"
	return r
}

func mustRead(path string) []byte {
	b, _ := os.ReadFile(path)
	return b
}

// writeFileAtomic replaces path by renaming a finished temp file over it,
// keeping the old file's mode.
func writeFileAtomic(path string, data []byte) error {
	mode := fs.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".kennel-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// buildOutputs is [builds] sorted by output path.
func (c *Config) buildOutputs() []string {
	outs := make([]string, 0, len(c.Builds))
	for o := range c.Builds {
		outs = append(outs, o)
	}
	sort.Strings(outs)
	return outs
}

// runBuilds runs every [builds] entry.
func (v *vault) runBuilds(cfg *Config, trashForeign bool) []buildResult {
	var rs []buildResult
	for _, out := range cfg.buildOutputs() {
		rs = append(rs, v.runBuild(out, cfg.Builds[out], cfg.BuildMarks[out], trashForeign))
	}
	return rs
}

// buildLine is the one line kennel prints for a build result.
func buildLine(r buildResult) string {
	out := tilde(r.Output)
	var s []string
	if r.Trashed != "" {
		s = append(s, fmt.Sprintf("moved %s to %s", out, tilde(r.Trashed)))
	}
	switch {
	case r.Problem != "":
		s = append(s, fmt.Sprintf("%s %s", out, r.Problem))
	case r.State == "wrote":
		s = append(s, fmt.Sprintf("wrote %s from %s", out, r.Recipe))
	case len(s) == 0:
		s = append(s, fmt.Sprintf("%s is current with %s", out, r.Recipe))
	}
	return strings.Join(s, "; ")
}

const buildUsage = "usage: kennel build"

// cmdBuild runs every build: `kennel build`.
func cmdBuild(cfg *Config, args []string) int {
	if len(args) != 0 {
		return failf(buildUsage)
	}
	if len(cfg.Builds) == 0 {
		fmt.Printf("no [builds] in %s\n", tilde(cfg.Path))
		return 0
	}
	v, err := openVault()
	if err != nil {
		return failf("%v", err)
	}
	code := 0
	for _, r := range v.runBuilds(cfg, true) {
		if r.Problem != "" {
			code = failf("%s", buildLine(r))
			continue
		}
		fmt.Println(buildLine(r))
	}
	return code
}

// buildsAfterSync runs the builds after a vault command or sync, so a synced
// snippet change reaches this machine's file. It never moves a file kennel
// did not build; doctor reports that one.
func (v *vault) buildsAfterSync(cfg *Config) {
	for _, r := range v.runBuilds(cfg, false) {
		if r.State == "wrote" || r.Problem != "" {
			fmt.Fprintln(os.Stderr, "kennel: "+buildLine(r))
		}
	}
}

// doctorBuilds is doctor's Builds section: read-only.
func doctorBuilds(cfg *Config, r *doctorReport) {
	if len(cfg.Builds) == 0 {
		r.info("no [builds] in the config")
		return
	}
	v := vaultAt()
	for _, out := range cfg.buildOutputs() {
		b := v.checkBuild(out, cfg.Builds[out], cfg.BuildMarks[out])
		o, rec := tilde(out), b.Recipe
		switch b.State {
		case "current":
			r.note(true, "%s is built from %s", o, rec)
		case "missing":
			r.note(false, "%s is missing; `kennel build` writes it from %s", o, rec)
		case "stale":
			r.note(false, "%s is out of date with %s; run `kennel build`", o, rec)
		case "foreign":
			r.note(false, "%s was not written by `kennel build`, or was edited since; `kennel build` moves it to the Trash and writes %s", o, rec)
		default:
			r.note(false, "%s %s", o, b.Problem)
		}
	}
}

// buildOf returns the [builds] output a file is, and whether it is one.
func (c *Config) buildOf(file string) (string, bool) {
	abs, err := filepath.Abs(expand(file))
	if err != nil {
		return "", false
	}
	_, ok := c.Builds[abs]
	return abs, ok
}

// buildUsers lists what still needs rel: each [builds] entry naming it as
// its recipe and, for a snippet, each recipe in the vault that includes it,
// whichever machine builds from that recipe. vault rm refuses while any does.
func (v *vault) buildUsers(cfg *Config, rel string) []string {
	var users []string
	for _, out := range cfg.buildOutputs() {
		if cfg.Builds[out] == rel {
			users = append(users, fmt.Sprintf("[builds] %s", tilde(out)))
		}
	}
	if !strings.HasPrefix(rel, "snippets/") {
		return users
	}
	ents, _ := os.ReadDir(filepath.Join(v.dir, "recipes"))
	for _, e := range ents {
		recipe := "recipes/" + e.Name()
		if !validRecipe(recipe) {
			continue
		}
		text, err := v.readVaultFile(recipe)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(lines(text), func(l string) bool { return includeOf(l) == rel }) {
			users = append(users, recipe)
		}
	}
	return users
}

// builtPath holds, per built file, the hash of the text kennel last wrote
// there.
func builtPath() string {
	return filepath.Join(home(), ".local", "state", "kennel", "built.json")
}

func builtHashes() map[string]string {
	all := map[string]string{}
	if b, err := os.ReadFile(builtPath()); err == nil {
		json.Unmarshal(b, &all)
	}
	return all
}

// recordBuilt notes the text kennel wrote to out.
func recordBuilt(out, text string) {
	all := builtHashes()
	h := shortHash(text)
	if all[out] == h {
		return
	}
	all[out] = h
	b, _ := json.MarshalIndent(all, "", "  ")
	if err := writeFileAtomic(builtPath(), b); err != nil {
		logf("build: recording %s: %v", out, err)
	}
}
