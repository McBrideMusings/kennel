package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// vaultLinksPath is the vault's links record: every link to a vault item that
// vault add and vault install made, in the links record's format. vault rm
// reads it to find links outside the harness homes it scans.
func vaultLinksPath() string {
	return filepath.Join(home(), ".local", "state", "kennel", "vault-links")
}

func recordVaultLink(path, target string) {
	if strings.ContainsAny(path+target, "\t\n") {
		return
	}
	updateRecordAt(vaultLinksPath(), func(rec map[string]string) bool {
		if rec[path] == target {
			return false
		}
		rec[path] = target
		return true
	})
}

// topItem is item for the commands that act on a whole item: skills/<name>,
// snippets/<name>.md, hooks/<name> or statuslines/<name>, present in the
// vault now.
func (v *vault) topItem(arg string) (string, error) {
	rel, err := v.item(arg)
	if err != nil {
		return "", err
	}
	dir, name := filepath.Split(rel)
	if (dir != "skills/" && dir != "snippets/" && dir != "hooks/" && dir != "statuslines/" && dir != "recipes/") || name == "" {
		return "", fmt.Errorf("%s is not a skill, snippet, hook, status line or recipe; name skills/<name>, snippets/<name>.md, hooks/<name>, statuslines/<name>, recipes/<name>.md or a bare name", rel)
	}
	if _, err := os.Lstat(filepath.Join(v.dir, rel)); err != nil {
		return "", fmt.Errorf("the vault holds no %s", rel)
	}
	return rel, nil
}

// lastCommit is the full sha of the last commit that changed rel.
func (v *vault) lastCommit(rel string) (string, error) {
	out, err := v.git("log", "-1", "--format=%H", "--", rel)
	if err != nil {
		return "", err
	}
	if sha := strings.TrimSpace(out); sha != "" {
		return sha, nil
	}
	return "", fmt.Errorf("no commits for %s", rel)
}

// treeEntry is one file of an item at a commit.
type treeEntry struct {
	mode string // git's mode: 100644, 100755 or 120000 for a link
	sha  string
}

// tree lists the files of rel at rev, keyed by their path relative to rel
// ("" for a snippet, which is one file).
func (v *vault) tree(rev, rel string) (map[string]treeEntry, error) {
	out, err := v.git("ls-tree", "-r", "-z", "--full-tree", rev, "--", rel)
	if err != nil {
		return nil, err
	}
	files := map[string]treeEntry{}
	for _, line := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		meta, p, ok := strings.Cut(line, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 || f[1] != "blob" {
			continue
		}
		r := strings.TrimPrefix(strings.TrimPrefix(p, rel), "/")
		files[r] = treeEntry{mode: f[0], sha: f[2]}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s does not exist at %s", rel, rev)
	}
	return files, nil
}

// writeItem writes rel as it was at rev to dst, which must not exist: the
// files git holds, so a file the vault folder has but git ignores stays out.
func (v *vault) writeItem(rev, rel, dst string) error {
	files, err := v.tree(rev, rel)
	if err != nil {
		return err
	}
	for r, e := range files {
		out := filepath.Join(dst, r)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		body, err := v.git("cat-file", "blob", e.sha)
		if err != nil {
			return err
		}
		switch e.mode {
		case "120000":
			err = os.Symlink(body, out)
		case "100755":
			err = os.WriteFile(out, []byte(body), 0o755)
		default:
			err = os.WriteFile(out, []byte(body), 0o644)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// placeCopy puts rel's files at rev in place of dst (a link into the vault,
// an earlier copy, or nothing) and records dst in config.toml's [copied]
// table. vault copy, unlink and update all go through it. An existing dst
// is replaced only when replace is set: the caller has checked it is a link
// into the vault or a copy that matches its recorded commit. The files are
// written beside dst and swapped in, then the record is written; when either
// step fails, dst is put back as it was. The two temp names are kennel's
// own, so a crash's leftovers are cleared first.
func (v *vault) placeCopy(cfg *Config, rel, rev, dst string, replace bool) error {
	origin := copyOrigin{Item: rel, Rev: rev}
	src, err := os.ReadFile(cfg.Path)
	if err != nil {
		return err
	}
	edited, err := setCopied(src, tilde(dst), origin.String())
	if err != nil {
		return fmt.Errorf("%s: %v", cfg.Path, err)
	}
	dir, base := filepath.Dir(dst), filepath.Base(dst)
	fresh, old := filepath.Join(dir, "."+base+".kennel-new"), filepath.Join(dir, "."+base+".kennel-old")
	_, lerr := os.Lstat(dst)
	had := lerr == nil
	if had && !replace {
		return fmt.Errorf("%s already exists; nothing was copied", tilde(dst))
	}
	os.RemoveAll(fresh)
	os.RemoveAll(old)
	if err := v.writeItem(rev, rel, fresh); err != nil {
		os.RemoveAll(fresh)
		return fmt.Errorf("copying %s: %v", rel, err)
	}
	restore := func(err error) error {
		if !had {
			return err
		}
		if rerr := os.Rename(old, dst); rerr != nil {
			return fmt.Errorf("%v; putting %s back failed too, it is at %s: %v", err, tilde(dst), tilde(old), rerr)
		}
		return err
	}
	if had {
		if err := os.Rename(dst, old); err != nil {
			os.RemoveAll(fresh)
			return err
		}
	}
	if err := os.Rename(fresh, dst); err != nil {
		os.RemoveAll(fresh)
		return restore(err)
	}
	// The record goes with the files: without it a copy could never update.
	if _, err := rewriteConfig(cfg, src, edited); err != nil {
		os.RemoveAll(dst)
		return restore(err)
	}
	// old is the replaced link or a copy that matched a vault commit, so
	// removing it loses nothing; a link goes, never what it points at.
	os.RemoveAll(old)
	return nil
}

// changedFiles lists the files of the copy at dst that differ from rel at
// rev: changed, added or gone. Finder's .DS_Store does not count.
func (v *vault) changedFiles(rev, rel, dst string) ([]string, error) {
	files, err := v.tree(rev, rel)
	if err != nil {
		return nil, err
	}
	var changed []string
	seen := map[string]bool{}
	err = filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() == ".DS_Store" {
			return nil
		}
		r, _ := filepath.Rel(dst, p)
		if r == "." {
			r = ""
		}
		seen[r] = true
		e, ok := files[r]
		if !ok {
			changed = append(changed, p)
			return nil
		}
		var have string
		if d.Type()&fs.ModeSymlink != 0 {
			have, err = os.Readlink(p)
		} else {
			var b []byte
			b, err = os.ReadFile(p)
			have = string(b)
		}
		if err != nil {
			return err
		}
		if want, err := v.git("cat-file", "blob", e.sha); err != nil || want != have || modeChanged(d, e) {
			changed = append(changed, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for r := range files {
		if !seen[r] {
			changed = append(changed, filepath.Join(dst, r))
		}
	}
	slices.Sort(changed)
	return changed, nil
}

// modeChanged reports whether a regular file's executable bit differs from
// the mode git recorded.
func modeChanged(d fs.DirEntry, e treeEntry) bool {
	if !d.Type().IsRegular() {
		return false
	}
	fi, err := d.Info()
	return err != nil || (fi.Mode()&0o111 != 0) != (e.mode == "100755")
}

// vaultInstall links a vault skill into a harness's skills folder, or a hook
// into its hooks folder. With no flag it fills the personal profile's home;
// --profile <name> (repeatable) fills those profiles' homes, --tool every
// profile's of that tool, and the install record in config.toml keeps the
// choice so doctor --fix fills a profile added later. --project <dir> links
// into a project instead. A status line goes to Claude's home.
func vaultInstall(v *vault, args []string) int {
	const use = "usage: kennel vault install <item> <claude|codex|pi> [--profile <name>]... | --tool | --project <dir>] [--event <Event> [--matcher <pattern>]]"
	var pos, profiles []string
	scope, wholeTool, event, matcher := "global", false, "", ""
	for i := 0; i < len(args); i++ {
		next := func() (string, bool) {
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}
		var ok bool
		switch {
		case args[i] == "--project":
			if scope, ok = next(); !ok {
				return failf(use)
			}
		case args[i] == "--profile":
			var p string
			if p, ok = next(); !ok {
				return failf(use)
			}
			profiles = append(profiles, p)
		case args[i] == "--tool":
			wholeTool = true
		case args[i] == "--event":
			if event, ok = next(); !ok {
				return failf(use)
			}
		case args[i] == "--matcher":
			if matcher, ok = next(); !ok {
				return failf(use)
			}
		case strings.HasPrefix(args[i], "--"):
			return failf(use)
		default:
			pos = append(pos, args[i])
		}
	}
	if len(pos) != 2 || wholeTool && len(profiles) > 0 || scope != "global" && (wholeTool || len(profiles) > 0) || matcher != "" && event == "" {
		return failf(use)
	}
	harness := pos[1]
	if !slices.Contains(harnessNames, harness) {
		return failf("unknown harness %q (claude, codex, pi)", harness)
	}
	rel, err := v.topItem(pos[0])
	if err != nil {
		return failf("%v", err)
	}
	kind := vaultKind(rel)
	if err := requireSupport(kind, harness, Links); err != nil {
		return failf("%v", err)
	}
	if kind == "skill" && isPlugin(filepath.Join(v.dir, rel)) {
		if err := requireSupport("plugin", harness, Links); err != nil {
			return failf("%v", err)
		}
	}
	if kind == "statusline" {
		return installStatusLine(v, rel, scope)
	}
	if event != "" && (kind != "hook" || harness != "claude") {
		return failf("--event registers a hook in Claude's settings.json; %s is not a hook for claude", rel)
	}
	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	if scope != "global" {
		return installIntoProject(v, cfg, rel, kind, harness, scope)
	}
	var targets []string
	switch {
	case wholeTool:
		targets = []string{harness}
	case len(profiles) == 0:
		targets = []string{harness + "/" + defaultInstallProfile}
	default:
		for _, p := range profiles {
			if t := harness + "/" + p; cfg.checkInstallTarget(t) != "" {
				return failf("%s", cfg.checkInstallTarget(t))
			}
			targets = append(targets, harness+"/"+p)
		}
	}
	if event != "" {
		for _, t := range targets {
			for _, h := range targetHomes(cfg, t) {
				if kindDirLinked(claudeSettingsIn(h)) {
					return failf("%s is a link into another home, so a hook registered there reaches every profile; give that profile its own settings.json first", tilde(claudeSettingsIn(h)))
				}
			}
		}
	}
	if kind == "skill" || kind == "hook" {
		for _, t := range targets {
			for _, h := range targetHomes(cfg, t) {
				if dir := installDir(rel, harness, h); kindDirLinked(dir) {
					return failf("%s is a link into another home, so an item placed there reaches every profile; take it out of that tool's shared list and run kennel doctor --fix first", tilde(dir))
				}
			}
		}
	}
	src, err := os.ReadFile(cfg.Path)
	if err != nil {
		return failf("%v", err)
	}
	edited, err := setInstalled(src, rel, recordTargets(cfg.Installed[rel], harness, targets))
	if err != nil {
		return failf("%s: %v", cfg.Path, err)
	}
	if _, err := rewriteConfig(cfg, src, edited); err != nil {
		return failf("%v", err)
	}
	if cfg, err = loadConfig(); err != nil {
		return failf("%v", err)
	}
	v.removeStaleInstall(cfg, rel, harness, targets)
	bad := 0
	for _, t := range targets {
		for _, h := range targetHomes(cfg, t) {
			if !isDir(h) {
				if err := os.MkdirAll(h, 0o755); err != nil {
					return failf("%v", err)
				}
			}
			if err := v.placeInstalled(rel, installDir(rel, harness, h)); err != nil {
				fmt.Fprintf(os.Stderr, "kennel: %v\n", err)
				bad++
			}
		}
		fmt.Printf("Installed %s for %s\n", rel, t)
	}
	if event != "" {
		if code := registerHook(cfg, rel, harness, targets, event, matcher); code != 0 {
			bad++
		}
	}
	if kind == "skill" && bad == 0 {
		return installVenv(v, filepath.Base(rel))
	}
	if bad > 0 {
		return 1
	}
	return 0
}

// installIntoProject links rel into a project's folder; a project install is
// not recorded, since it lives in the project and not in a profile.
func installIntoProject(v *vault, cfg *Config, rel, kind, harness, scope string) int {
	sc, err := resolveScope(cfg, scope, harness)
	if err != nil {
		return failf("%v", err)
	}
	dir := sc.skillDirs(sc.Kind)[0]
	if kind == "hook" {
		dir = sc.hookDir(sc.Kind)
	}
	dst := filepath.Join(dir, filepath.Base(rel))
	if _, ok := cfg.Copied[tilde(dst)]; ok {
		return failf("%s is a recorded copy of the vault; kennel vault update keeps it, or remove it to link instead", tilde(dst))
	}
	already, trashed, err := v.placeLink(rel, dst)
	if err != nil {
		return failf("%v", err)
	}
	if already {
		fmt.Printf("Already linked: %s → %s\n", tilde(dst), tilde(filepath.Join(v.dir, rel)))
	} else {
		fmt.Printf("Installed %s for %s\n  %s → %s\n", rel, harness, tilde(dst), tilde(filepath.Join(v.dir, rel)))
		if trashed != "" {
			fmt.Printf("  the original matched the vault and is in the Trash: %s\n", tilde(trashed))
		}
	}
	if kind == "skill" {
		return installVenv(v, filepath.Base(rel))
	}
	return 0
}

// installVenv builds a just-linked skill's venv when it declares
// requirements.txt; the link stands either way.
func installVenv(v *vault, skill string) int {
	data, ok, err := v.requirementsOf(skill)
	if err != nil {
		return failf("%v", err)
	}
	if !ok {
		return 0
	}
	if venvOf(skill, data).State == "current" {
		fmt.Printf("  venv: %s (current)\n", tilde(venvDir(skill)))
		return 0
	}
	unlockVault() // a build can take minutes; edits keep committing meanwhile
	if _, err := v.buildVenv(skill); err != nil {
		return failf("the link stands, but skills/%s's venv was not built: %v", skill, err)
	}
	fmt.Printf("  venv: %s (built from %s)\n", tilde(venvDir(skill)), venvRequirements)
	return 0
}

// placeLink links dst to the vault item rel. An entry already at dst is
// kept unless its files equal rel's last commit: then it goes to the Trash
// and the link takes its place, and a failed link moves it back. A
// different entry refuses, naming what differs.
func (v *vault) placeLink(rel, dst string) (already bool, trashed string, err error) {
	target := filepath.Join(v.dir, rel)
	fi, lerr := os.Lstat(dst)
	had := lerr == nil
	if had && fi.Mode()&fs.ModeSymlink != 0 {
		if got, _ := os.Readlink(dst); got == target {
			recordVaultLink(dst, target)
			return true, "", nil
		}
		return false, "", fmt.Errorf("%s already exists; nothing was moved", tilde(dst))
	}
	if had {
		rev, err := v.lastCommit(rel)
		if err != nil {
			return false, "", err
		}
		changed, err := v.changedFiles(rev, rel, dst)
		if err != nil {
			return false, "", err
		}
		if len(changed) > 0 {
			for i, p := range changed {
				changed[i] = tilde(p)
			}
			return false, "", fmt.Errorf("%s differs from the vault's %s (%s); nothing was moved", tilde(dst), rel, strings.Join(changed, ", "))
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, "", err
	}
	if had {
		if trashed, err = trash(dst); err != nil {
			return false, "", err
		}
	}
	if err := os.Symlink(target, dst); err != nil {
		if had {
			if rerr := os.Rename(trashed, dst); rerr != nil {
				return false, "", fmt.Errorf("%v; putting %s back failed too, it is at %s: %v", err, tilde(dst), tilde(trashed), rerr)
			}
		}
		return false, "", err
	}
	recordVaultLink(dst, target)
	logf("vault install: linked %s -> %s", dst, target)
	if had {
		logf("vault install: original %s matched %s, moved to %s", dst, rel, trashed)
	}
	return false, trashed, nil
}

// vaultLink is one link on this machine that resolves into a vault item.
type vaultLink struct {
	Path      string   `json:"path"`
	Item      string   `json:"item"`
	Harnesses []string `json:"harnesses"`          // the harnesses that read the folder it sits in
	Scope     string   `json:"scope"`              // global, project, or "" when no harness reads its folder
	Project   string   `json:"project,omitempty"`  // the project root, for a project link
	Dangling  bool     `json:"dangling,omitempty"` // the vault no longer holds Item
}

// itemKinds are the vault's top-level folders, one per kind of item.
var itemKinds = []string{"skills", "snippets", "hooks", "statuslines", "recipes"}

// linkedItem is the vault item the link at p points into, and whether the
// vault no longer holds it. It resolves the link's own target, so a link to
// an item home removed still names it; ok is false for a link that points
// anywhere else.
func (v *vault) linkedItem(p string) (item string, dangling, ok bool) {
	t, err := os.Readlink(p)
	if err != nil {
		return "", false, false
	}
	if !filepath.IsAbs(t) {
		// a relative target starts from the link's real folder, as the OS reads it
		dir := filepath.Dir(p)
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		t = filepath.Join(dir, t)
	}
	rel, err := v.relPath(t)
	if err != nil {
		return "", false, false
	}
	kind, rest, _ := strings.Cut(rel, "/")
	name, _, _ := strings.Cut(rest, "/")
	if name == "" || !slices.Contains(itemKinds, kind) {
		return "", false, false
	}
	item = kind + "/" + name
	_, err = os.Lstat(filepath.Join(v.dir, item))
	return item, errors.Is(err, fs.ErrNotExist), true
}

// heldAt is the last commit at which the vault held rel: its last commit
// while it exists, else the newest commit before its removal that has it.
func (v *vault) heldAt(rel string) (string, error) {
	out, err := v.git("log", "--format=%H", "--", rel)
	if err != nil {
		return "", err
	}
	for _, c := range strings.Fields(out) {
		if _, err := v.git("rev-parse", "-q", "--verify", c+":"+rel); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("no commit holds %s", rel)
}

// linkIndex finds every link on this machine into the vault: the recorded
// ones, and every entry of each folder a harness links vault items into (its
// skills folders, and its hooks folder and home where compat says vault
// install links there), in the base home and each profile's home. A link to
// an item the vault no longer holds is listed Dangling. stale lists the
// recorded paths that are gone or no longer links; it changes nothing.
func linkIndex(v *vault, cfg *Config) (links []vaultLink, stale []string, err error) {
	if _, err := filepath.EvalSymlinks(v.dir); err != nil {
		return nil, nil, err
	}
	rec, err := readRecordAt(vaultLinksPath())
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, err
	}
	candidates := map[string]bool{}
	for p := range rec {
		candidates[p] = true
	}
	global := map[string][]string{}  // folder -> the harnesses that read it
	project := map[string][]string{} // folder relative to a project root -> harnesses
	linksInto := func(kind, h string) bool {
		c, err := compatCell(kind, h)
		return err == nil && c.Support == Links
	}
	for _, h := range harnessNames {
		homes := []string{toolBase(cfg, h)}
		for _, prof := range cfg.profileNames() {
			if hm := cfg.Profiles[prof][h]; hm != "" {
				homes = append(homes, hm)
			}
		}
		for _, hm := range homes {
			sc := &harnessScope{Kind: "global", Home: hm, cfg: cfg, harness: h}
			dirs := sc.skillDirs("global")
			if linksInto("hook", h) {
				dirs = append(dirs, sc.hookDir("global"))
			}
			if linksInto("statusline", h) {
				dirs = append(dirs, sc.in("global"))
			}
			for _, dir := range dirs {
				if !slices.Contains(global[dir], h) {
					global[dir] = append(global[dir], h)
				}
				ents, _ := os.ReadDir(dir)
				for _, e := range ents {
					candidates[filepath.Join(dir, e.Name())] = true
				}
			}
		}
		const r = "/kennel-project-root"
		sc := &harnessScope{Kind: "project", Root: r, cfg: cfg, harness: h}
		dirs := sc.skillDirs("project")
		if linksInto("hook", h) {
			dirs = append(dirs, sc.hookDir("project"))
		}
		for _, d := range dirs {
			rel := strings.TrimPrefix(d, r+"/")
			project[rel] = append(project[rel], h)
		}
	}
	for p := range candidates {
		// Only a path that is gone or no longer a link leaves the record: a
		// folder on an unmounted volume still holds its link.
		fi, err := os.Lstat(p)
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			if rec[p] != "" && (os.IsNotExist(err) || err == nil) {
				stale = append(stale, p)
			}
			continue
		}
		item, dangling, ok := v.linkedItem(p)
		if !ok {
			continue
		}
		l := vaultLink{Path: p, Item: item, Dangling: dangling, Harnesses: []string{}}
		dir := filepath.Dir(p)
		if hs, ok := global[dir]; ok {
			l.Harnesses, l.Scope = hs, "global"
		} else {
			for rel, hs := range project {
				if proj, ok := strings.CutSuffix(dir, "/"+rel); ok {
					l.Harnesses, l.Scope, l.Project = hs, "project", proj
					break
				}
			}
		}
		links = append(links, l)
	}
	slices.SortFunc(links, func(a, b vaultLink) int { return strings.Compare(a.Path, b.Path) })
	return links, stale, nil
}

// vaultLinks finds every link that resolves to rel or into it, and drops
// the recorded links that are gone or point elsewhere from the record.
func vaultLinks(v *vault, cfg *Config, rel string) ([]string, error) {
	links, stale, err := linkIndex(v, cfg)
	if err != nil {
		return nil, err
	}
	if len(stale) > 0 {
		updateRecordAt(vaultLinksPath(), func(rec map[string]string) bool {
			for _, p := range stale {
				delete(rec, p)
			}
			return true
		})
	}
	var linked []string
	for _, l := range links {
		if l.Item == rel {
			linked = append(linked, l.Path)
		}
	}
	return linked, nil
}

// vaultRm moves an item to the Trash and commits its removal, once no link
// points at it. Its history stays in the vault.
func vaultRm(v *vault, arg string) int {
	rel, err := v.topItem(arg)
	if err != nil {
		return failf("%v", err)
	}
	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	linked, err := vaultLinks(v, cfg, rel)
	if err != nil {
		return failf("%v", err)
	}
	recorded := recordedLinks(cfg, rel)
	linked = slices.DeleteFunc(linked, func(p string) bool { return slices.Contains(recorded, p) })
	if len(linked) > 0 {
		for _, p := range linked {
			fmt.Printf("linked    %s\n", tilde(p))
		}
		return failf("%s is still linked from %d place(s); remove those links first", rel, len(linked))
	}
	if users := v.buildUsers(cfg, rel); len(users) > 0 {
		for _, u := range users {
			fmt.Printf("used by   %s\n", u)
		}
		return failf("%s is still used by %d recipe or build(s); remove it from those first", rel, len(users))
	}
	// The install record's own links go with it, and only a link into the vault.
	for _, p := range recorded {
		if got, err := os.Readlink(p); err == nil && got == filepath.Join(v.dir, rel) {
			os.Remove(p)
		}
	}
	if strings.HasPrefix(rel, "hooks/") {
		var homes []string
		for _, t := range cfg.Installed[rel] {
			if strings.HasPrefix(t, "claude") {
				homes = append(homes, targetHomes(cfg, t)...)
			}
		}
		unregisterHook(rel, homes)
	}
	if err := forgetInstalled(cfg, rel); err != nil {
		return failf("%v", err)
	}
	// To the Trash, not deleted: a file the item's own .gitignore hides has
	// no copy in the vault's history.
	trashed, err := trash(filepath.Join(v.dir, rel))
	if err != nil {
		return failf("%v", err)
	}
	if _, err := v.commitPaths("rm "+rel, rel); err != nil {
		return failf("%v", err)
	}
	logf("vault rm: %s, moved to %s", rel, trashed)
	fmt.Printf("Removed %s\n  Files: %s\n  kennel vault log %s lists its commits\n", rel, tilde(trashed), rel)
	v.pruneVenvs()
	return 0
}

// vaultCopy writes a vault item into a project as plain files and records
// where it came from in config.toml's [copied] table.
func vaultCopy(v *vault, args []string) int {
	if len(args) != 2 {
		return failf("usage: kennel vault copy <item> <path>")
	}
	rel, err := v.topItem(args[0])
	if err != nil {
		return failf("%v", err)
	}
	dst, err := filepath.Abs(expand(args[1]))
	if err != nil {
		return failf("%v", err)
	}
	if isDir(dst) {
		dst = filepath.Join(dst, filepath.Base(rel))
	}
	if _, err := os.Lstat(dst); err == nil {
		return failf("%s already exists; nothing was copied", tilde(dst))
	}
	if inVault(v, dst) {
		return failf("%s is inside the vault", tilde(dst))
	}
	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	rev, err := v.lastCommit(rel)
	if err != nil {
		return failf("%v", err)
	}
	if err := v.placeCopy(cfg, rel, rev, dst, false); err != nil {
		return failf("%v", err)
	}
	origin := copyOrigin{Item: rel, Rev: rev}
	logf("vault copy: %s -> %s (%s)", rel, dst, origin)
	fmt.Printf("Copied %s at %s\n  to %s\n  recorded in %s [copied]\n", rel, rev, tilde(dst), tilde(cfg.Path))
	return 0
}

// inVault reports whether p, or the nearest folder above it that exists,
// resolves into the vault.
func inVault(v *vault, p string) bool {
	root, err := filepath.EvalSymlinks(v.dir)
	if err != nil {
		return false
	}
	for q := p; ; q = filepath.Dir(q) {
		if real, err := filepath.EvalSymlinks(q); err == nil {
			real = filepath.Join(real, strings.TrimPrefix(p, q))
			return real == root || strings.HasPrefix(real, root+"/")
		}
		if filepath.Dir(q) == q {
			return false
		}
	}
}

// vaultUpdate brings a recorded copy to its item's last commit. A copy whose
// files differ from the commit it records holds edits of its own, so it is
// left as it is.
func vaultUpdate(v *vault, arg string) int {
	dst, err := filepath.Abs(expand(arg))
	if err != nil {
		return failf("%v", err)
	}
	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	origin, ok := cfg.Copied[dst]
	if !ok {
		return failf("%s has no [copied] entry in %s", tilde(dst), tilde(cfg.Path))
	}
	if _, err := os.Lstat(filepath.Join(v.dir, origin.Item)); err != nil {
		return failf("the vault no longer holds %s", origin.Item)
	}
	rev, err := v.lastCommit(origin.Item)
	if err != nil {
		return failf("%v", err)
	}
	if rev == origin.Rev {
		fmt.Printf("Up to date: %s matches %s at %s\n", tilde(dst), origin.Item, rev)
		return 0
	}
	if _, err := os.Lstat(dst); err != nil {
		return failf("%v", err)
	}
	changed, err := v.changedFiles(origin.Rev, origin.Item, dst)
	if err != nil {
		return failf("%v", err)
	}
	if len(changed) > 0 {
		for _, p := range changed {
			fmt.Printf("edited    %s\n", tilde(p))
		}
		return failf("%s differs from %s at %s in %d file(s); nothing was updated", tilde(dst), origin.Item, origin.Rev, len(changed))
	}
	if err := v.placeCopy(cfg, origin.Item, rev, dst, true); err != nil {
		return failf("%v", err)
	}
	next := copyOrigin{Item: origin.Item, Rev: rev}
	logf("vault update: %s %s -> %s", dst, origin, next)
	fmt.Printf("Updated %s\n  %s → %s\n", tilde(dst), origin, next)
	return 0
}
