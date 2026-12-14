package main

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
)

const profileUsage = `usage: kennel profile [--json]                          each profile and the folder it uses for each tool
       kennel profile add <name> <tool>=<folder>...    add a [profiles.<name>] table to config.toml
       kennel profile set <name> <tool> <folder>       set one tool's folder in a profile
       kennel profile rm <name>                        delete a profile's table (no route may name it)`

// cmdProfile lists the profiles, or adds, changes or deletes one in
// config.toml. A profile is a name for one folder per tool; a tool it does not
// name uses that tool's base folder.
func cmdProfile(cfg *Config, args []string) int {
	if len(args) == 0 {
		return profileList(cfg, false)
	}
	if len(args) == 1 && args[0] == "--json" {
		return profileList(cfg, true)
	}
	src, err := os.ReadFile(cfg.Path)
	if err != nil {
		return failf("%v", err)
	}
	var out []byte
	switch args[0] {
	case "add":
		if len(args) < 3 {
			return failf("%s", profileUsage)
		}
		out, err = profileAdd(cfg, src, args[1], args[2:])
	case "set":
		if len(args) != 4 {
			return failf("%s", profileUsage)
		}
		out, err = profileSet(cfg, src, args[1], args[2], args[3])
	case "rm":
		if len(args) != 2 {
			return failf("%s", profileUsage)
		}
		out, err = profileRm(cfg, src, args[1])
	default:
		return failf("unknown profile command %q\n%s", args[0], profileUsage)
	}
	if err != nil {
		return failf("%v", err)
	}
	if err := writeFileAtomic(cfg.Path, out); err != nil {
		return failf("%v", err)
	}
	logf("profile %s: %s", args[0], strings.Join(args[1:], " "))
	fmt.Printf("profile %s %s in %s\n", args[1], map[string]string{"add": "added", "set": "changed", "rm": "deleted"}[args[0]], tilde(cfg.Path))
	return 0
}

// profileList prints one row per profile: each tool and the folder the
// profile uses for it (the tool's base folder when the profile names none).
func profileList(cfg *Config, asJSON bool) int {
	if asJSON {
		// profile → tool → absolute folder, for scripts
		out := map[string]map[string]string{}
		for _, prof := range cfg.profileNames() {
			out[prof] = map[string]string{}
			for _, tool := range cfg.toolNames() {
				h, ok := cfg.Profiles[prof][tool]
				if !ok {
					h = cfg.Tools[tool].Base
				}
				out[prof][tool] = h
			}
		}
		return printJSON(out)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, prof := range cfg.profileNames() {
		cells := []string{prof}
		for _, tool := range cfg.toolNames() {
			h, ok := cfg.Profiles[prof][tool]
			if !ok {
				h = cfg.Tools[tool].Base
			}
			cells = append(cells, tool+" "+tilde(h))
		}
		fmt.Fprintln(w, strings.Join(cells, "\t"))
	}
	w.Flush()
	return 0
}

func checkProfileName(name string) error {
	if name == "" || strings.ContainsAny(name, " \t:,\"'[]=.#/") {
		return fmt.Errorf("a profile name has no spaces or any of : , . / [ ] = # or quotes; route rows are read by it")
	}
	return nil
}

// checkProfileFolder checks a tool and folder pair a profile names.
func checkProfileFolder(cfg *Config, tool, folder string) error {
	t, ok := cfg.Tools[tool]
	if !ok {
		return fmt.Errorf("no [tools.%s] in %s (tools: %s)", tool, cfg.Path, strings.Join(cfg.toolNames(), ", "))
	}
	if folder == "" {
		return fmt.Errorf("%s needs a folder", tool)
	}
	if expand(folder) == t.Base {
		return fmt.Errorf("%s: %s is the base folder; leave %s out of the profile to use it", tool, folder, tool)
	}
	return nil
}

// profileAdd returns src with a new [profiles.<name>] table holding each
// tool = "folder" line.
func profileAdd(cfg *Config, src []byte, name string, pairs []string) ([]byte, error) {
	if err := checkProfileName(name); err != nil {
		return nil, err
	}
	if _, ok := cfg.Profiles[name]; ok {
		return nil, fmt.Errorf("[profiles.%s] already exists; `kennel profile set` changes it", name)
	}
	var b bytes.Buffer
	seen := map[string]bool{}
	for _, p := range pairs {
		tool, folder, ok := strings.Cut(p, "=")
		if !ok {
			return nil, fmt.Errorf("%q is not <tool>=<folder>", p)
		}
		if err := checkProfileFolder(cfg, tool, folder); err != nil {
			return nil, err
		}
		if seen[tool] {
			return nil, fmt.Errorf("%s is given twice", tool)
		}
		seen[tool] = true
		fmt.Fprintf(&b, "%s = %s\n", tool, strconv.Quote(folder))
	}
	out := append([]byte{}, src...)
	if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	if len(out) > 0 {
		out = append(out, '\n')
	}
	out = append(out, "[profiles."+name+"]\n"...)
	return append(out, b.Bytes()...), nil
}

// profileSet returns src with the profile's entry for tool set to folder,
// keeping the entry's key, indentation and comment. An entry written as a
// { home, shared } table is left for a hand edit, since a plain folder would
// drop its list.
func profileSet(cfg *Config, src []byte, name, tool, folder string) ([]byte, error) {
	if _, ok := cfg.Profiles[name]; !ok {
		return nil, fmt.Errorf("no [profiles.%s] in %s (profiles: %s)", name, cfg.Path, strings.Join(cfg.profileNames(), ", "))
	}
	if err := checkProfileFolder(cfg, tool, folder); err != nil {
		return nil, err
	}
	if _, own := cfg.Shared[name][tool]; own {
		return nil, fmt.Errorf("[profiles.%s] %s is a { home, shared } table; edit it by hand", name, tool)
	}
	return setTableEntry(src, "profiles."+name, tool, tool, folder)
}

// profileRm returns src without the profile's table, refusing while a route
// row names the profile.
func profileRm(cfg *Config, src []byte, name string) ([]byte, error) {
	if _, ok := cfg.Profiles[name]; !ok {
		return nil, fmt.Errorf("no [profiles.%s] in %s (profiles: %s)", name, cfg.Path, strings.Join(cfg.profileNames(), ", "))
	}
	lines, err := readRoutes()
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		if l.isRoute() && l.profile == name {
			return nil, fmt.Errorf("%s routes to %s; run `kennel route --clear %s` first", l.path, name, l.path)
		}
	}
	for _, item := range sortedKeys(cfg.Installed) {
		for _, t := range cfg.Installed[item] {
			if strings.HasSuffix(t, "/"+name) {
				return nil, fmt.Errorf("[installed] records %s for %s; run `kennel vault install %s %s --profile <other>` first", item, t, item, strings.SplitN(t, "/", 2)[0])
			}
		}
	}
	start, end, ok := profileBlock(src, name)
	if !ok {
		return nil, fmt.Errorf("[profiles.%s] is not a plain table in %s; edit it by hand", name, cfg.Path)
	}
	return append(append([]byte{}, src[:start]...), src[end:]...), nil
}

// profileBlock finds the [profiles.<name>] header line and the lines under it,
// up to the next table header, with the blank lines that separate it.
func profileBlock(src []byte, name string) (start, end int, ok bool) {
	off, in := 0, false
	for _, l := range bytes.SplitAfter(src, []byte("\n")) {
		t := strings.TrimSpace(stripComment(string(l)))
		if strings.HasPrefix(t, "[") {
			if in {
				break
			}
			h := strings.Join(strings.Fields(t), "")
			if h == "[profiles."+name+"]" || h == `[profiles."`+name+`"]` {
				in, start = true, off
			}
		}
		off += len(l)
		if in {
			end = off
		}
	}
	for in && end > start && src[end-1] == '\n' && end >= 2 && src[end-2] == '\n' {
		end--
	}
	return start, end, in
}
