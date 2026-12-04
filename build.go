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
// written. The built file marks each part with a block-level HTML comment
// naming its source and the hash of the text it was built with; Claude Code
// strips those comments before loading. The first line carries the recipe's
// hash and a hash of the rest, so kennel tells an edited file from one it
// wrote, and an edit can go back to the part's source without overwriting a
// change another machine made to a part this one left alone.

const (
	buildHeaderPrefix = "<!-- kennel build "
	buildHeaderSuffix = " — edit freely; kennel build writes each part back to its source -->"
	partPrefix        = "<!-- kennel: "
	partSuffix        = " -->"
)

// buildPart is one stretch of a built file and the vault file it came from.
type buildPart struct {
	Source string // recipes/<name>.md or snippets/<name>.md
	Hash   string // short hash of the text as built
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

// recipeForm is a recipe as a build reads it back from its parts: whole
// lines, each include written as @snippets/<name>.md with no spaces around it.
func recipeForm(text string) string {
	var b strings.Builder
	for _, l := range lines(text) {
		if inc := includeOf(l); inc != "" {
			l = "@" + inc + "\n"
		}
		b.WriteString(l)
	}
	return b.String()
}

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

// renderBuild writes parts as a built file: the header, then each part under
// its marker.
func renderBuild(recipe, recipeText string, parts []buildPart) string {
	var body strings.Builder
	for _, p := range parts {
		body.WriteString(partPrefix + p.Source + " sha256:" + shortHash(p.Text) + partSuffix + "\n")
		body.WriteString(p.Text)
	}
	return buildHeader(recipe, shortHash(recipeForm(recipeText)), body.String()) + body.String()
}

func buildHeader(recipe, recipeHash, body string) string {
	sum := sha256.Sum256([]byte(body))
	return buildHeaderPrefix + recipe + " recipe:" + recipeHash + " sha256:" + hex.EncodeToString(sum[:]) + buildHeaderSuffix + "\n"
}

// parsedBuild is a built file read back.
type parsedBuild struct {
	Recipe     string
	RecipeHash string // the recipe's hash when built
	Parts      []buildPart
	Edited     bool // the body no longer matches the header's hash
}

// parseBuild reads a built file. ok is false for a file kennel did not
// build; err names a build whose header or markers were damaged.
func parseBuild(text string) (b parsedBuild, ok bool, err error) {
	first, body, _ := strings.Cut(text, "\n")
	rest, found := strings.CutPrefix(first, buildHeaderPrefix)
	if !found {
		return b, false, nil
	}
	rest, found = strings.CutSuffix(rest, buildHeaderSuffix)
	var rh string
	if found {
		var sum string
		b.Recipe, rest, _ = strings.Cut(rest, " recipe:")
		rh, sum, found = strings.Cut(rest, " sha256:")
		found = found && len(sum) == 64
	}
	if !found || !validRecipe(b.Recipe) {
		return b, true, fmt.Errorf("its first line is a damaged kennel build header")
	}
	b.RecipeHash = rh
	b.Edited = buildHeader(b.Recipe, rh, body) != first+"\n"
	for _, l := range lines(body) {
		t := strings.TrimSuffix(l, "\n")
		if m, isMarker := strings.CutPrefix(t, partPrefix); isMarker && strings.HasSuffix(m, partSuffix) {
			src, h, _ := strings.Cut(strings.TrimSuffix(m, partSuffix), " sha256:")
			if src != b.Recipe && includeOf("@"+src) == "" {
				return b, true, fmt.Errorf("a marker names %s, which is neither %s nor snippets/<name>.md", src, b.Recipe)
			}
			b.Parts = append(b.Parts, buildPart{Source: src, Hash: h})
			continue
		}
		if len(b.Parts) == 0 {
			return b, true, fmt.Errorf("it has text before the first <!-- kennel: … --> marker")
		}
		b.Parts[len(b.Parts)-1].Text += l
	}
	return b, true, nil
}

// writeBackPlan works out which vault files an edited build changes: each
// snippet whose part was edited, and the recipe when any of its own text
// was or a part was removed, added or moved. A source this machine last
// wrote back from out counts as unchanged in the vault, so a second edit to
// one part goes back too. It returns an error, and plans nothing, when a
// source changed both in the build and in the vault since the build, or
// when one snippet's two parts were edited to different texts.
func (v *vault) writeBackPlan(out string, b parsedBuild) (map[string]string, error) {
	edited := map[string]string{}
	var recipe strings.Builder
	for _, p := range b.Parts {
		if p.Source == b.Recipe {
			recipe.WriteString(p.Text)
			continue
		}
		recipe.WriteString("@" + p.Source + "\n")
		if shortHash(p.Text) == p.Hash {
			continue
		}
		if prev, seen := edited[p.Source]; seen && prev != p.Text {
			return nil, fmt.Errorf("%s appears twice, edited to different texts; make both the same", p.Source)
		}
		edited[p.Source] = p.Text
	}
	built := map[string]string{}
	for _, p := range b.Parts {
		if p.Source != b.Recipe {
			built[p.Source] = p.Hash
		}
	}
	if shortHash(recipe.String()) != b.RecipeHash {
		edited[b.Recipe] = recipe.String()
		built[b.Recipe] = b.RecipeHash
	}
	ours := writtenBack(out)
	plan := map[string]string{}
	for rel, text := range edited {
		raw, err := os.ReadFile(filepath.Join(v.dir, rel))
		cur := wholeLines(string(raw))
		if rel == b.Recipe {
			cur = recipeForm(string(raw))
		}
		switch {
		case err == nil && cur == text:
			continue // already there, as after an earlier write-back
		case err == nil && (shortHash(cur) == built[rel] || shortHash(cur) == ours[rel]):
			plan[rel] = text
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return nil, err
		default:
			return nil, fmt.Errorf("%s changed both here and in the vault since this build; copy your edit into %s, then move this file aside and run `kennel build`", rel, tilde(filepath.Join(v.dir, rel)))
		}
	}
	return plan, nil
}

// buildResult is what one build did, for its printed line and doctor.
type buildResult struct {
	Output    string   `json:"output"`
	Recipe    string   `json:"recipe"`
	State     string   `json:"state"` // current, wrote, missing, edited, stale, foreign, error
	WroteBack []string `json:"wrote_back,omitempty"`
	Trashed   string   `json:"trashed,omitempty"`
	Problem   string   `json:"problem,omitempty"`
}

// checkBuild reads one build's state without writing anything.
func (v *vault) checkBuild(out, recipe string) buildResult {
	r := buildResult{Output: out, Recipe: recipe}
	fail := func(format string, a ...any) buildResult {
		r.State, r.Problem = "error", fmt.Sprintf(format, a...)
		return r
	}
	fi, err := os.Lstat(out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.State = "missing"
	case err != nil:
		return fail("%v", err)
	case fi.Mode()&fs.ModeSymlink != 0:
		return fail("is a link; a build writes a real file, so remove the link or take it out of [builds]")
	case !fi.Mode().IsRegular():
		return fail("is not a file")
	}
	var cur []byte
	if r.State == "" {
		if cur, err = os.ReadFile(out); err != nil {
			return fail("%v", err)
		}
		b, ok, perr := parseBuild(string(cur))
		switch {
		case !ok:
			r.State = "foreign"
			return r
		case perr != nil:
			return fail("%v; fix it by hand, or move the file aside and run `kennel build`", perr)
		case b.Recipe != recipe:
			return fail("was built from %s, but [builds] names %s; move the file aside and run `kennel build`", b.Recipe, recipe)
		case b.Edited:
			r.State = "edited"
			return r
		}
	}
	parts, text, err := v.buildParts(recipe)
	if err != nil {
		return fail("%v", err)
	}
	if r.State == "" {
		r.State = "current"
		if renderBuild(recipe, text, parts) != string(cur) {
			r.State = "stale"
		}
	}
	return r
}

// runBuild brings one output up to date: it writes an edited build's parts
// back into the vault and commits them, moves a file kennel did not build to
// the Trash when trashForeign is set, then writes the output from the recipe.
func (v *vault) runBuild(out, recipe string, trashForeign bool) buildResult {
	r := v.checkBuild(out, recipe)
	switch r.State {
	case "error", "current":
		return r
	case "foreign":
		if !trashForeign {
			r.Problem = "is not a kennel build; `kennel build` moves it to the Trash and writes the build"
			return r
		}
		t, err := trash(out)
		if err != nil {
			r.State, r.Problem = "error", err.Error()
			return r
		}
		r.Trashed = t
		logf("build: moved %s to %s", out, t)
	case "edited":
		wrote, err := v.writeBack(out)
		if err != nil {
			r.State, r.Problem = "error", err.Error()
			return r
		}
		r.WroteBack = wrote
	}
	parts, text, err := v.buildParts(recipe)
	if err != nil {
		r.State, r.Problem = "error", err.Error()
		return r
	}
	built := renderBuild(recipe, text, parts)
	if cur, err := os.ReadFile(out); err == nil && string(cur) == built {
		r.State = "current"
		return r
	}
	if err := writeFileAtomic(out, []byte(built)); err != nil {
		r.State, r.Problem = "error", err.Error()
		return r
	}
	recordWrittenBack(out, nil) // the new markers carry what the vault holds
	logf("build: wrote %s from %s", out, recipe)
	r.State = "wrote"
	return r
}

// writeBack writes an edited build's changed parts into the vault files
// they name and commits them. It returns the files it changed.
func (v *vault) writeBack(out string) ([]string, error) {
	cur, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	b, ok, err := parseBuild(string(cur))
	if !ok || err != nil {
		return nil, fmt.Errorf("%s is not a readable kennel build: %v", tilde(out), err)
	}
	plan, err := v.writeBackPlan(out, b)
	if err != nil {
		return nil, err
	}
	changed := make([]string, 0, len(plan))
	for rel := range plan {
		changed = append(changed, rel)
	}
	sort.Strings(changed)
	if len(changed) == 0 {
		return nil, nil
	}
	for _, rel := range changed {
		if err := writeFileAtomic(filepath.Join(v.dir, rel), []byte(plan[rel])); err != nil {
			return nil, err
		}
	}
	if _, err := v.commitPaths("write back edits from "+tilde(out), changed...); err != nil {
		return nil, err
	}
	rec := writtenBack(out)
	for _, rel := range changed {
		rec[rel] = shortHash(plan[rel])
	}
	recordWrittenBack(out, rec)
	logf("build: wrote back %s into %s", out, strings.Join(changed, ", "))
	if v.remote != "" {
		startSync()
	}
	return changed, nil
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
		rs = append(rs, v.runBuild(out, cfg.Builds[out], trashForeign))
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
	if len(r.WroteBack) > 0 {
		s = append(s, fmt.Sprintf("wrote edits in %s back to %s", out, strings.Join(r.WroteBack, ", ")))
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
		if r.State == "wrote" || len(r.WroteBack) > 0 || r.Problem != "" {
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
		b := v.checkBuild(out, cfg.Builds[out])
		o, rec := tilde(out), b.Recipe
		switch b.State {
		case "current":
			r.note(true, "%s is built from %s", o, rec)
		case "missing":
			r.note(false, "%s is missing; `kennel build` writes it from %s", o, rec)
		case "stale":
			r.note(false, "%s is out of date with %s; run `kennel build`", o, rec)
		case "edited":
			r.note(false, "%s was edited since it was built; `kennel build` writes the edits back to their sources", o)
		case "foreign":
			r.note(false, "%s is not a kennel build; `kennel build` moves it to the Trash and writes %s", o, rec)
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

// writtenBackPath holds, per built file, the hash of each source's text as
// this machine last wrote it back since the file was last written: the
// file's markers still carry the hashes from before that write-back.
func writtenBackPath() string {
	return filepath.Join(home(), ".local", "state", "kennel", "written-back.json")
}

func readWrittenBack() map[string]map[string]string {
	all := map[string]map[string]string{}
	if b, err := os.ReadFile(writtenBackPath()); err == nil {
		json.Unmarshal(b, &all)
	}
	return all
}

// writtenBack is out's record, empty when it has none.
func writtenBack(out string) map[string]string {
	if rec := readWrittenBack()[out]; rec != nil {
		return rec
	}
	return map[string]string{}
}

// recordWrittenBack replaces out's record; nil drops it.
func recordWrittenBack(out string, rec map[string]string) {
	all := readWrittenBack()
	if _, had := all[out]; rec == nil && !had {
		return
	}
	if rec == nil {
		delete(all, out)
	} else {
		all[out] = rec
	}
	b, _ := json.MarshalIndent(all, "", "  ")
	if err := writeFileAtomic(writtenBackPath(), b); err != nil {
		logf("build: recording write-back for %s: %v", out, err)
	}
}
