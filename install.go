package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// defaultInstallProfile is the profile `kennel vault install` fills when
// no --profile or --tool names another.
const defaultInstallProfile = "personal"

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// validInstalledItem reports whether item names a vault item an install
// record can hold: a skill or a hook.
func validInstalledItem(item string) bool {
	dir, name := filepath.Split(item)
	d := strings.TrimSuffix(dir, "/")
	return (d == "skills" || d == "hooks") && validName(name)
}

// checkInstallTarget returns what is wrong with one [installed] target, or "".
// A target is "<tool>" (every profile of the tool) or "<tool>/<profile>".
func (c *Config) checkInstallTarget(t string) string {
	tool, prof, one := strings.Cut(t, "/")
	if !slices.Contains(harnessNames, tool) {
		return fmt.Sprintf("target %q starts with an unknown tool (claude, codex, pi)", t)
	}
	if one && prof != defaultInstallProfile {
		if _, ok := c.Profiles[prof]; !ok {
			return fmt.Sprintf("target %q names profile %q, which config.toml does not define", t, prof)
		}
	}
	return ""
}

// installHome is the home a profile gives a tool: its own folder, or the
// tool's base when the profile names none.
func installHome(cfg *Config, prof, tool string) string {
	h, _ := profileHome(cfg, prof, tool)
	return h
}

// targetHomes lists the homes one target reaches, each once.
func targetHomes(cfg *Config, t string) []string {
	tool, prof, one := strings.Cut(t, "/")
	if one {
		return []string{installHome(cfg, prof, tool)}
	}
	homes := []string{installHome(cfg, defaultInstallProfile, tool)}
	for _, p := range cfg.profileNames() {
		if h := installHome(cfg, p, tool); !slices.Contains(homes, h) {
			homes = append(homes, h)
		}
	}
	return homes
}

// installDir is the folder inside a tool home that holds items of rel's kind.
func installDir(rel, tool, home string) string {
	if strings.HasPrefix(rel, "hooks/") {
		return filepath.Join(home, "hooks")
	}
	sc := &harnessScope{Kind: "global", harness: tool, Home: home}
	return sc.skillDirs("global")[0]
}

// installTargetsFor is the tool's targets in an item's record.
func installTargetsFor(targets []string, tool string) []string {
	var out []string
	for _, t := range targets {
		if strings.SplitN(t, "/", 2)[0] == tool {
			out = append(out, t)
		}
	}
	return out
}

// setInstalled returns src with [installed] holding value for item.
func setInstalled(src []byte, item string, targets []string) ([]byte, error) {
	return setTableEntry(src, "installed", item, strconv.Quote(item), strings.Join(targets, " "))
}

// recordTargets is an item's targets with tool's replaced by now.
func recordTargets(old []string, tool string, now []string) []string {
	var out []string
	for _, t := range old {
		if strings.SplitN(t, "/", 2)[0] != tool {
			out = append(out, t)
		}
	}
	out = append(out, now...)
	sort.Strings(out)
	return out
}

// kindDirLinked reports a folder inside a profile home that is a link into
// the base: an item placed there would land in the base for every profile.
func kindDirLinked(dir string) bool {
	fi, err := os.Lstat(dir)
	return err == nil && fi.Mode()&fs.ModeSymlink != 0
}

// placeInstalled links vault item rel into dir and says what it did.
func (v *vault) placeInstalled(rel, dir string) error {
	if kindDirLinked(dir) {
		return fmt.Errorf("%s is a link into another home, so an item placed there reaches every profile; take %s out of that tool's shared list, then run kennel doctor --fix", tilde(dir), filepath.Base(dir))
	}
	dst := filepath.Join(dir, filepath.Base(rel))
	already, trashed, err := v.placeLink(rel, dst)
	if err != nil {
		return err
	}
	if !already {
		fmt.Fprintf(confirm(), "linked    %s → %s\n", tilde(dst), tilde(filepath.Join(v.dir, rel)))
		if trashed != "" {
			fmt.Fprintf(confirm(), "          the original matched the vault and is in the Trash: %s\n", tilde(trashed))
		}
	}
	return nil
}

// removeStaleInstall unlinks rel from each home of tool outside keep, only
// where the entry is the link kennel made into the vault.
func (v *vault) removeStaleInstall(cfg *Config, rel, tool string, keep []string) {
	want := map[string]bool{}
	for _, t := range keep {
		for _, h := range targetHomes(cfg, t) {
			want[installDir(rel, tool, h)] = true
		}
	}
	all := append([]string{installDir(rel, tool, installHome(cfg, defaultInstallProfile, tool))}, nil...)
	homes := []string{installHome(cfg, defaultInstallProfile, tool)}
	for _, p := range cfg.profileNames() {
		all = append(all, installDir(rel, tool, installHome(cfg, p, tool)))
		homes = append(homes, installHome(cfg, p, tool))
	}
	if tool == "claude" && strings.HasPrefix(rel, "hooks/") {
		var gone []string
		for _, h := range homes {
			if !want[installDir(rel, tool, h)] {
				gone = append(gone, h)
			}
		}
		unregisterHook(rel, gone)
	}
	done := map[string]bool{}
	for _, dir := range all {
		if want[dir] || done[dir] || kindDirLinked(dir) {
			continue
		}
		done[dir] = true
		dst := filepath.Join(dir, filepath.Base(rel))
		if got, err := os.Readlink(dst); err == nil && got == filepath.Join(v.dir, rel) {
			if os.Remove(dst) == nil {
				fmt.Fprintf(confirm(), "unlinked  %s\n", tilde(dst))
			}
		}
	}
}

// syncInstalls makes every home match the install record: each recorded item
// linked into each home its targets reach, which also fills a profile added
// after the item was installed. It reports what it cannot place and returns
// their count; it removes nothing.
func syncInstalls(cfg *Config, v *vault) int {
	bad := 0
	for _, item := range sortedKeys(cfg.Installed) {
		if _, err := os.Lstat(filepath.Join(v.dir, item)); err != nil {
			fmt.Fprintf(os.Stderr, "kennel: [installed] %s is not in the vault\n", item)
			bad++
			continue
		}
		for _, t := range cfg.Installed[item] {
			tool := strings.SplitN(t, "/", 2)[0]
			for _, h := range targetHomes(cfg, t) {
				if !isDir(h) {
					continue
				}
				if err := v.placeInstalled(item, installDir(item, tool, h)); err != nil {
					fmt.Fprintf(os.Stderr, "kennel: %s into %s: %v\n", item, tilde(h), err)
					bad++
				}
			}
		}
	}
	return bad
}

// missingInstalls lists each recorded link that is absent from a home that
// exists, for doctor.
func missingInstalls(cfg *Config, v *vault) []string {
	var out []string
	for _, item := range sortedKeys(cfg.Installed) {
		for _, t := range cfg.Installed[item] {
			tool := strings.SplitN(t, "/", 2)[0]
			for _, h := range targetHomes(cfg, t) {
				if !isDir(h) {
					continue
				}
				dst := filepath.Join(installDir(item, tool, h), filepath.Base(item))
				if got, err := os.Readlink(dst); err != nil || got != filepath.Join(v.dir, item) {
					out = append(out, fmt.Sprintf("%s is recorded for %s but %s is not its link into the vault", item, t, tilde(dst)))
				}
			}
		}
	}
	return out
}

// materializeUnshared turns each link a profile home still holds into the
// base's item, for an item the profile no longer shares, into a real item of
// its own: a folder of the same entries (links stay links), or a copy of the
// file. A skills or hooks folder's links into the vault are written into the
// install record for the tool, so the profile keeps what it had and
// `vault install --profile` narrows it afterward. Nothing in the base changes.
func materializeUnshared(cfg *Config, v *vault) int {
	checks := unsharedChecks(cfg, "")
	if len(checks) == 0 {
		return 0
	}
	src, err := os.ReadFile(cfg.Path)
	if err != nil {
		return failf("%v", err)
	}
	edited, record := src, map[string][]string{}
	for item, ts := range cfg.Installed {
		record[item] = ts
	}
	bad := 0
	for _, c := range checks {
		tool := strings.SplitN(c.label, "/", 2)[1]
		if err := os.Remove(c.path); err != nil {
			fmt.Fprintf(os.Stderr, "kennel: %s: %v\n", tilde(c.path), err)
			bad++
			continue
		}
		if err := copyEntry(c.target, c.path); err != nil {
			os.RemoveAll(c.path)
			if rerr := os.Symlink(c.target, c.path); rerr != nil {
				err = fmt.Errorf("%v; putting the link back failed too: %v", err, rerr)
			}
			fmt.Fprintf(os.Stderr, "kennel: %s: %v\n", tilde(c.path), err)
			bad++
			continue
		}
		logf("link: %s was a link to %s; it is now its own copy", c.path, c.target)
		fmt.Fprintf(confirm(), "copied    %s (was a link to %s)\n", tilde(c.path), tilde(c.target))
		if name := filepath.Base(c.path); name == "skills" || name == "hooks" {
			ents, _ := os.ReadDir(c.path)
			for _, e := range ents {
				if item, dangling, ok := v.linkedItem(filepath.Join(c.path, e.Name())); ok && !dangling && validInstalledItem(item) && strings.HasPrefix(item, name+"/") {
					prof := strings.SplitN(c.label, "/", 2)[0]
					now := installTargetsFor(record[item], tool)
					if len(now) == 0 {
						now = []string{tool + "/" + defaultInstallProfile}
					}
					if !slices.Contains(now, tool) && !slices.Contains(now, tool+"/"+prof) {
						now = append(now, tool+"/"+prof)
					}
					record[item] = recordTargets(record[item], tool, now)
				}
			}
		}
	}
	for _, item := range sortedKeys(record) {
		if slices.Equal(record[item], cfg.Installed[item]) {
			continue
		}
		if edited, err = setInstalled(edited, item, record[item]); err != nil {
			return failf("%s: %v", cfg.Path, err)
		}
	}
	if string(edited) != string(src) {
		if _, err := rewriteConfig(cfg, src, edited); err != nil {
			return failf("%v", err)
		}
		fmt.Fprintf(confirm(), "recorded  the vault items the copies hold in %s [installed]\n", tilde(cfg.Path))
	}
	if bad > 0 {
		return 1
	}
	return 0
}

// copyEntry copies the file or folder at src to dst. A link inside is copied
// as a link with the same target.
func copyEntry(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		t, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(t, dst)
	case fi.IsDir():
		if err := os.MkdirAll(dst, fi.Mode().Perm()|0o700); err != nil {
			return err
		}
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := copyEntry(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	default:
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, fi.Mode().Perm())
	}
}

// recordedLinks are the paths the install record says rel is linked at.
func recordedLinks(cfg *Config, rel string) []string {
	var out []string
	for _, t := range cfg.Installed[rel] {
		tool := strings.SplitN(t, "/", 2)[0]
		for _, h := range targetHomes(cfg, t) {
			if p := filepath.Join(installDir(rel, tool, h), filepath.Base(rel)); !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// dropInstalled returns src without item's [installed] line.
func dropInstalled(src []byte, item string) []byte {
	var out []byte
	in := false
	for _, l := range bytes.SplitAfter(src, []byte("\n")) {
		t := strings.TrimSpace(stripComment(strings.TrimRight(string(l), "\r\n")))
		if strings.HasPrefix(t, "[") {
			in = strings.Join(strings.Fields(t), "") == "[installed]"
		} else if k, _, ok := tomlKey(t); in && ok && k == item {
			continue
		}
		out = append(out, l...)
	}
	return out
}

// forgetInstalled removes item's record from config.toml.
func forgetInstalled(cfg *Config, item string) error {
	if _, ok := cfg.Installed[item]; !ok {
		return nil
	}
	src, err := os.ReadFile(cfg.Path)
	if err != nil {
		return err
	}
	_, err = rewriteConfig(cfg, src, dropInstalled(src, item))
	return err
}
