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

// vaultItem is one skill, snippet, hook or status line in the vault.
type vaultItem struct {
	Name  string      `json:"name"`
	Item  string      `json:"item"`            // skills/<name>, snippets/<name>.md, hooks/<name> or statuslines/<name>
	Path  string      `json:"path"`            // the item in the vault folder
	Files []string    `json:"files,omitempty"` // a skill's files, relative to Path
	Links []vaultLink `json:"links"`           // this machine's links to it; null for a kind no harness links
	Venv  *venvState  `json:"venv,omitempty"`  // a skill's venv, when it declares requirements.txt
	// Plugin marks a skill holding .claude-plugin/plugin.json, which Claude loads as a plugin.
	Plugin bool     `json:"plugin,omitempty"`
	Builds []string `json:"builds,omitempty"` // a recipe's [builds] outputs on this machine
}

// vaultCopyState is one [copied] record and whether the vault moved ahead of it.
type vaultCopyState struct {
	Path   string `json:"path"`
	Item   string `json:"item"`
	Rev    string `json:"rev"`  // the commit the copy was made from
	Head   string `json:"head"` // the item's last commit; empty when the vault no longer holds it
	Behind bool   `json:"behind"`
}

type vaultList struct {
	Dir         string           `json:"dir"`
	Skills      []vaultItem      `json:"skills"`
	Snippets    []vaultItem      `json:"snippets"`
	Hooks       []vaultItem      `json:"hooks"`
	Statuslines []vaultItem      `json:"statuslines"`
	Recipes     []vaultItem      `json:"recipes"`
	Copies      []vaultCopyState `json:"copies"`
}

// vaultLs lists the vault's items with the links on this machine to each,
// and each recorded copy with whether its item has a newer commit than the
// one it was copied from. It changes nothing.
func vaultLs(v *vault, args []string) int {
	asJSON := false
	for _, a := range args {
		if a != "--json" {
			return failf("usage: kennel vault ls [--json]")
		}
		asJSON = true
	}
	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	links, _, err := linkIndex(v, cfg)
	if err != nil {
		return failf("%v", err)
	}
	l := vaultList{Dir: v.dir, Skills: []vaultItem{}, Snippets: []vaultItem{}, Hooks: []vaultItem{}, Statuslines: []vaultItem{}, Recipes: []vaultItem{}, Copies: []vaultCopyState{}}
	for _, kind := range itemKinds {
		ents, err := os.ReadDir(filepath.Join(v.dir, kind))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return failf("%v", err)
		}
		for _, e := range ents {
			p := filepath.Join(v.dir, kind, e.Name())
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			it := vaultItem{Name: e.Name(), Item: kind + "/" + e.Name(), Path: p}
			if kind != "snippets" && kind != "recipes" {
				it.Links = []vaultLink{}
				for _, lk := range links {
					if lk.Item == it.Item {
						it.Links = append(it.Links, lk)
					}
				}
			}
			if kind == "skills" {
				if !e.IsDir() {
					continue
				}
				// one unreadable skill still lists, with no files, so the
				// rest of the vault shows
				it.Files, _ = listFiles(p)
				it.Plugin = slices.Contains(it.Files, pluginManifest)
				if data, ok, _ := v.requirementsOf(e.Name()); ok {
					st := venvOf(e.Name(), data)
					it.Venv = &st
				}
				l.Skills = append(l.Skills, it)
			} else if kind == "statuslines" || kind == "hooks" {
				if !e.Type().IsRegular() {
					continue
				}
				if kind == "hooks" {
					l.Hooks = append(l.Hooks, it)
				} else {
					l.Statuslines = append(l.Statuslines, it)
				}
			} else if kind == "recipes" && e.Type().IsRegular() && validRecipe(it.Item) {
				it.Name = strings.TrimSuffix(e.Name(), ".md")
				it.Builds = []string{}
				for _, out := range cfg.buildOutputs() {
					if cfg.Builds[out] == it.Item {
						it.Builds = append(it.Builds, out)
					}
				}
				l.Recipes = append(l.Recipes, it)
			} else if kind == "snippets" && e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".md") {
				it.Name = strings.TrimSuffix(e.Name(), ".md")
				l.Snippets = append(l.Snippets, it)
			}
		}
	}
	for path, o := range cfg.Copied {
		c := vaultCopyState{Path: path, Item: o.Item, Rev: o.Rev}
		if _, err := os.Lstat(filepath.Join(v.dir, o.Item)); err == nil {
			c.Head, _ = v.lastCommit(o.Item)
		}
		c.Behind = c.Head != "" && c.Head != c.Rev
		l.Copies = append(l.Copies, c)
	}
	slices.SortFunc(l.Copies, func(a, b vaultCopyState) int { return strings.Compare(a.Path, b.Path) })
	if asJSON {
		return printJSON(l)
	}
	for _, it := range slices.Concat(l.Skills, l.Snippets, l.Hooks, l.Statuslines, l.Recipes) {
		label := it.Item
		if it.Builds != nil {
			if len(it.Builds) == 0 {
				fmt.Printf("%s  builds nothing on this machine\n", label)
				continue
			}
			for i, o := range it.Builds {
				it.Builds[i] = tilde(o)
			}
			fmt.Printf("%s  builds %s\n", label, strings.Join(it.Builds, ", "))
			continue
		}
		if it.Plugin {
			label += "  (plugin)"
		}
		switch {
		case it.Links == nil:
			fmt.Println(label)
		case len(it.Links) == 0:
			fmt.Printf("%s  not linked\n", label)
		default:
			fmt.Printf("%s  linked:\n", label)
			for _, lk := range it.Links {
				where := strings.Join(lk.Harnesses, ", ")
				if lk.Project != "" {
					where += ", project " + tilde(lk.Project)
				}
				if where == "" {
					where = "no harness reads this folder"
				}
				fmt.Printf("    %s  (%s)\n", tilde(lk.Path), where)
			}
		}
		if it.Venv != nil {
			fmt.Printf("    venv %s  %s\n", tilde(it.Venv.Dir), it.Venv.State)
		}
	}
	for _, c := range l.Copies {
		state := "up to date"
		switch {
		case c.Head == "":
			state = "the vault no longer holds it"
		case c.Behind:
			state = "vault has " + c.Head[:min(7, len(c.Head))] + "; kennel vault update " + tilde(c.Path)
		}
		fmt.Printf("copied    %s  %s@%s  %s\n", tilde(c.Path), c.Item, c.Rev[:min(7, len(c.Rev))], state)
	}
	return 0
}

// vaultUnlink replaces a link to a vault item with the item's files at the
// last commit that holds it, and records the copy in config.toml's [copied]
// table. A link to an item home removed gets the files from before the
// removal. Removing the link deletes no file: the vault keeps the item.
func vaultUnlink(v *vault, arg string) int {
	dst, err := filepath.Abs(expand(arg))
	if err != nil {
		return failf("%v", err)
	}
	fi, err := os.Lstat(dst)
	if err != nil {
		return failf("%v", err)
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return failf("%s is not a link", tilde(dst))
	}
	rel, dangling, ok := v.linkedItem(dst)
	if !ok {
		target, _ := os.Readlink(dst)
		return failf("%s links to %s, which is no vault item", tilde(dst), tilde(target))
	}
	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	if slices.Contains(recordedLinks(cfg, rel), dst) {
		if !dangling {
			return failf("%s is recorded in [installed], so doctor --fix would link it back; move the record with kennel vault install %s <tool> --profile <name> first", tilde(dst), rel)
		}
		if err := forgetInstalled(cfg, rel); err != nil { // the vault dropped the item: nothing is left to install
			return failf("%v", err)
		}
		if cfg, err = loadConfig(); err != nil {
			return failf("%v", err)
		}
	}
	rev, err := v.heldAt(rel)
	if err != nil {
		return failf("%v", err)
	}
	if dangling {
		logf("vault unlink: %s links to %s, which the vault no longer holds; copying it from %s", dst, rel, rev)
	}
	if err := v.placeCopy(cfg, rel, rev, dst, true); err != nil {
		return failf("%v", err)
	}
	origin := copyOrigin{Item: rel, Rev: rev}
	logf("vault unlink: %s -> files of %s (%s)", dst, rel, origin)
	fmt.Printf("Unlinked %s\n  now a copy of %s at %s\n  recorded in %s [copied]\n", tilde(dst), rel, rev, tilde(cfg.Path))
	return 0
}
