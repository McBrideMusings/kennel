package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// builtinEnv names the variable each known program reads its home from. The
// vendors pick these names, so they ship in the binary; a tool's `env` key in
// the config replaces one if a vendor renames it.
var builtinEnv = map[string]string{
	"claude": "CLAUDE_CONFIG_DIR",
	"codex":  "CODEX_HOME",
	"pi":     "PI_CODING_AGENT_DIR",
}

type Tool struct {
	Name      string
	Env       string
	EnvSource string // "built-in" or "config"
	Base      string
	Shared    []string
}

// Share links one tool's files into another tool's home. A file share has
// Links; a folder share has Into and either Items or All (items = "*"), which
// links every entry of Source not named in Exclude.
type Share struct {
	Name    string
	Source  string
	Links   []string
	Into    string
	Items   []string
	All     bool
	Exclude []string
}

// itemsValue is a folder share's `items`: an array of names, or "*".
type itemsValue struct {
	all   bool
	names []string
}

func (v *itemsValue) UnmarshalTOML(data any) error {
	switch d := data.(type) {
	case string:
		if d != "*" {
			return fmt.Errorf("items = %q: write \"*\" or an array of names", d)
		}
		v.all = true
	case []any:
		for _, e := range d {
			name, ok := e.(string)
			if !ok {
				return fmt.Errorf("items holds %v, which is not a string", e)
			}
			v.names = append(v.names, name)
		}
	default:
		return fmt.Errorf("items must be \"*\" or an array of names")
	}
	return nil
}

// validName reports whether item is one name inside a folder.
func validName(item string) bool {
	return item != "" && !strings.Contains(item, "/") && item != "." && item != ".."
}

// HooksOptIn says which tools get Claude's portable and adapter hooks.
// Both off writes nothing.
type HooksOptIn struct {
	Codex bool `toml:"codex"`
	Pi    bool `toml:"pi"`
}

type Config struct {
	Path       string
	Hooks      HooksOptIn
	Shares     map[string]*Share
	Tools      map[string]*Tool
	Profiles   map[string]map[string]string   // profile → tool → home
	Shared     map[string]map[string][]string // profile → tool → its own shared list, when it has one
	Copied     map[string]copyOrigin          // a copy's absolute path → the vault item and commit it came from
	Installed  map[string][]string            // a vault item → the homes it is installed in: "<tool>" for every profile of the tool, "<tool>/<profile>" for one
	Contexts   map[string]*AgentContext       // [contexts] merged over the built-ins
	Builds     map[string]string              // a built file's absolute path → its vault recipe, recipes/<name>.md
	BuildMarks map[string]bool                // built files that carry a source line above each part
	Env        map[string]*ProfileEnv         // profile → the variables a folder routed to it gets
}

// copyOrigin is a [copied] value, "vault:<item>@<sha>": the vault item a copy
// came from and the commit it matches.
type copyOrigin struct {
	Item string
	Rev  string
}

func (o copyOrigin) String() string { return "vault:" + o.Item + "@" + o.Rev }

// parseCopyOrigin reads a [copied] value.
func parseCopyOrigin(s string) (copyOrigin, bool) {
	rest, ok := strings.CutPrefix(s, "vault:")
	i := strings.LastIndex(rest, "@")
	if !ok || i <= 0 {
		return copyOrigin{}, false
	}
	o := copyOrigin{Item: rest[:i], Rev: rest[i+1:]}
	dir, name := filepath.Split(o.Item)
	if !slices.Contains(itemKinds, strings.TrimSuffix(dir, "/")) || !validName(name) || o.Rev == "" || strings.Trim(o.Rev, "0123456789abcdef") != "" {
		return copyOrigin{}, false
	}
	return o, true
}

// profileTool is one tool's entry in a [profiles.<p>] table: a home string,
// which shares the tool's own list, or { home = "...", shared = [...] },
// whose list replaces it for that home. problem holds what is wrong with an
// entry of any other shape, for loadConfig to report with its names.
type profileTool struct {
	home    string
	shared  []string
	table   bool
	problem string
}

func (p *profileTool) UnmarshalTOML(data any) error {
	switch d := data.(type) {
	case string:
		p.home = d
	case map[string]any:
		p.table = true
		for k := range d {
			if k != "home" && k != "shared" {
				p.problem = fmt.Sprintf("has unknown key %q; a table takes home and shared", k)
				return nil
			}
		}
		h, isPath := d["home"].(string)
		list, isList := d["shared"].([]any)
		switch {
		case d["home"] != nil && !isPath:
			p.problem = "home must be a path"
			return nil
		case d["shared"] != nil && !isList:
			p.problem = "shared must be an array of names"
			return nil
		}
		if !isPath || !isList {
			p.problem = "needs both `home` (a path) and `shared` (an array of names; [] shares nothing)"
			return nil
		}
		p.home = h
		p.shared = []string{}
		for _, e := range list {
			name, ok := e.(string)
			if !ok {
				p.problem = fmt.Sprintf("shared holds %v, which is not a string", e)
				return nil
			}
			p.shared = append(p.shared, name)
		}
	default:
		p.problem = "must be a home path or { home = \"...\", shared = [...] }"
	}
	return nil
}

type rawTool struct {
	Env    string   `toml:"env"`
	Base   string   `toml:"base"`
	Shared []string `toml:"shared"`
}

type rawShare struct {
	Source  string     `toml:"source"`
	Links   []string   `toml:"links"`
	Into    string     `toml:"into"`
	Items   itemsValue `toml:"items"`
	Exclude []string   `toml:"exclude"`
}

// rawVault is the [vault] table; vaultRemote reads it on its own.
type rawVault struct {
	Home string `toml:"home"` // the git URL of the vault's home repository
}

type rawConfig struct {
	Vault     rawVault                          `toml:"vault"`
	Hooks     HooksOptIn                        `toml:"hooks"`
	Shares    map[string]rawShare               `toml:"shares"`
	Tools     map[string]rawTool                `toml:"tools"`
	Profiles  map[string]map[string]profileTool `toml:"profiles"`
	Copied    map[string]string                 `toml:"copied"`
	Installed map[string]string                 `toml:"installed"`
	Contexts  map[string]rawContext             `toml:"contexts"`
	Builds    map[string]rawBuild               `toml:"builds"`
	Env       map[string]rawProfileEnv          `toml:"env"`
}

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		fatalf("cannot find the home directory: %v", err)
	}
	return h
}

func configDir() string {
	if d := os.Getenv("KENNEL_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(home(), ".config", "kennel")
}

func configPath() string { return filepath.Join(configDir(), "config.toml") }
func routesPath() string { return filepath.Join(configDir(), "routes") }

// expand turns a leading ~ into the home directory and cleans the result.
func expand(p string) string {
	if p == "~" {
		return home()
	}
	if strings.HasPrefix(p, "~/") {
		p = filepath.Join(home(), p[2:])
	}
	return filepath.Clean(p)
}

// tilde is expand's inverse, for paths written back to a file or shown.
func tilde(p string) string {
	h := home()
	if p == h {
		return "~"
	}
	if strings.HasPrefix(p, h+"/") {
		return "~" + p[len(h):]
	}
	return p
}

func loadConfig() (*Config, error) {
	path := configPath()
	var raw rawConfig
	md, err := toml.DecodeFile(path, &raw)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no config at %s (see `kennel help config`)", path)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		return nil, fmt.Errorf("%s: unknown key %s", path, und[0])
	}

	cfg := &Config{Path: path, Hooks: raw.Hooks, Tools: map[string]*Tool{}, Profiles: map[string]map[string]string{}, Shared: map[string]map[string][]string{}, Shares: map[string]*Share{}, Copied: map[string]copyOrigin{}, Installed: map[string][]string{}, Builds: map[string]string{}, BuildMarks: map[string]bool{}}
	var problems []string
	cfg.Contexts, problems = buildContexts(raw.Contexts)
	for p, v := range raw.Copied {
		o, ok := parseCopyOrigin(v)
		switch abs := expand(p); {
		case !filepath.IsAbs(abs):
			problems = append(problems, fmt.Sprintf("[copied] %q must be an absolute path or start with ~/", p))
		case !ok:
			problems = append(problems, fmt.Sprintf("[copied] %q = %q must be \"vault:skills/<name>@<sha>\", \"vault:snippets/<name>.md@<sha>\", \"vault:hooks/<name>@<sha>\" or \"vault:statuslines/<name>@<sha>\"", p, v))
		default:
			cfg.Copied[abs] = o
		}
	}
	for item, v := range raw.Installed {
		if !validInstalledItem(item) {
			problems = append(problems, fmt.Sprintf("[installed] %q must name a vault item, \"skills/<name>\" or \"hooks/<name>\"", item))
			continue
		}
		cfg.Installed[item] = strings.Fields(v)
	}
	for p, rb := range raw.Builds {
		recipe := rb.Recipe
		switch abs := expand(p); {
		case !filepath.IsAbs(abs):
			problems = append(problems, fmt.Sprintf("[builds] %q must be an absolute path or start with ~/", p))
		case !validRecipe(recipe):
			problems = append(problems, fmt.Sprintf("[builds] %q = %q must name a recipe, \"recipes/<name>.md\"", p, recipe))
		default:
			cfg.Builds[abs] = recipe
			cfg.BuildMarks[abs] = rb.Marks
		}
	}
	for name, rt := range raw.Tools {
		t := &Tool{Name: name, Env: rt.Env, EnvSource: "config", Base: rt.Base, Shared: rt.Shared}
		if t.Env == "" {
			t.Env, t.EnvSource = builtinEnv[name], "built-in"
		}
		if t.Env == "" {
			problems = append(problems, fmt.Sprintf("[tools.%s] needs `env`: kennel has no built-in variable for %q", name, name))
		}
		if !md.IsDefined("tools", name, "base") {
			problems = append(problems, fmt.Sprintf("[tools.%s] needs `base`", name))
		}
		if !md.IsDefined("tools", name, "shared") {
			problems = append(problems, fmt.Sprintf("[tools.%s] needs `shared` (write `shared = []` to share nothing)", name))
		}
		t.Base = expand(t.Base)
		for _, item := range t.Shared {
			if !validName(item) {
				problems = append(problems, fmt.Sprintf("[tools.%s] shared item %q must be one name inside the base home", name, item))
			}
		}
		cfg.Tools[name] = t
	}
	for prof, homes := range raw.Profiles {
		if prof == "" || strings.ContainsAny(prof, " \t:,") {
			problems = append(problems, fmt.Sprintf("[profiles.%q] needs a name without spaces, ':' or ','; routes rows are read by them", prof))
		}
		cfg.Profiles[prof], cfg.Shared[prof] = map[string]string{}, map[string][]string{}
		for tool, pt := range homes {
			t, ok := cfg.Tools[tool]
			if !ok {
				problems = append(problems, fmt.Sprintf("[profiles.%s] names tool %q, which has no [tools.%s] block", prof, tool, tool))
				continue
			}
			if pt.problem != "" {
				problems = append(problems, fmt.Sprintf("[profiles.%s] %s %s", prof, tool, pt.problem))
				continue
			}
			if pt.table {
				cfg.Shared[prof][tool] = pt.shared
				for _, item := range pt.shared {
					if !validName(item) {
						problems = append(problems, fmt.Sprintf("[profiles.%s] %s shared item %q must be one name inside the base home", prof, tool, item))
					}
				}
			}
			h := expand(pt.home)
			if h == t.Base {
				problems = append(problems, fmt.Sprintf("[profiles.%s] %s home is the base home; leave %s out of the profile to use the base", prof, tool, tool))
			}
			cfg.Profiles[prof][tool] = h
		}
	}
	for _, item := range sortedKeys(cfg.Installed) {
		for _, t := range cfg.Installed[item] {
			if msg := cfg.checkInstallTarget(t); msg != "" {
				problems = append(problems, fmt.Sprintf("[installed] %q: %s", item, msg))
			}
		}
	}
	broken := map[string]bool{} // shares with a problem of their own sit out the overlap check
	for name, rs := range raw.Shares {
		before := len(problems)
		isFile := md.IsDefined("shares", name, "links")
		isFolder := md.IsDefined("shares", name, "into") || md.IsDefined("shares", name, "items")
		if rs.Source == "" {
			problems = append(problems, fmt.Sprintf("[shares.%s] needs `source`", name))
		}
		switch {
		case isFile && isFolder:
			problems = append(problems, fmt.Sprintf("[shares.%s] has both `links` and `into`/`items`; use one kind of share", name))
		case !isFile && !isFolder:
			problems = append(problems, fmt.Sprintf("[shares.%s] needs `links` (one file) or `into` and `items` (folders)", name))
		case isFolder && (rs.Into == "" || !rs.Items.all && len(rs.Items.names) == 0):
			problems = append(problems, fmt.Sprintf("[shares.%s] a folder share needs both `into` and `items`", name))
		case isFile && len(rs.Links) == 0:
			problems = append(problems, fmt.Sprintf("[shares.%s] `links` is empty", name))
		}
		if md.IsDefined("shares", name, "exclude") && !rs.Items.all {
			problems = append(problems, fmt.Sprintf("[shares.%s] `exclude` needs `items = \"*\"`; with a list, leave the name out of `items`", name))
		}
		s := &Share{Name: name, Source: expand(rs.Source), Into: rs.Into, Items: rs.Items.names, All: rs.Items.all, Exclude: rs.Exclude}
		if s.Into != "" {
			s.Into = expand(s.Into)
		}
		for _, l := range rs.Links {
			s.Links = append(s.Links, expand(l))
		}
		for _, item := range append(slices.Clone(rs.Items.names), rs.Exclude...) {
			if !validName(item) {
				problems = append(problems, fmt.Sprintf("[shares.%s] item %q must be one name with no /", name, item))
			}
		}
		cfg.Shares[name] = s
		broken[name] = len(problems) > before
	}
	// Each link path belongs to one share, listed once: a second claim would
	// leave apply, undo and doctor following whichever share sorted first. A
	// share with items = "*" claims every name in its into but its excludes
	// and dotfiles, since what source holds changes after the config loads.
	claimed, stars := map[string]string{}, map[string]string{}
	for _, name := range cfg.shareNames() {
		if s := cfg.Shares[name]; !broken[name] && s.All {
			if owner, ok := stars[s.Into]; ok {
				problems = append(problems, fmt.Sprintf("[shares.%s] and [shares.%s] both link every entry into %s; one folder takes one items = \"*\" share", owner, name, tilde(s.Into)))
				continue
			}
			stars[s.Into] = name
		}
	}
	// starClaim names the items = "*" share that owns path p, if one does.
	starClaim := func(p string) (string, bool) {
		dir, base := filepath.Dir(p), filepath.Base(p)
		star, ok := stars[dir]
		if !ok || strings.HasPrefix(base, ".") || slices.Contains(cfg.Shares[star].Exclude, base) {
			return "", false
		}
		return star, true
	}
	for _, name := range cfg.shareNames() {
		if broken[name] {
			continue
		}
		s := cfg.Shares[name]
		paths := slices.Clone(s.Links)
		for _, item := range s.Items {
			paths = append(paths, filepath.Join(s.Into, item))
		}
		for _, p := range paths {
			if star, ok := starClaim(p); ok {
				dir, base := filepath.Dir(p), filepath.Base(p)
				problems = append(problems, fmt.Sprintf("[shares.%s] links every entry into %s, and [shares.%s] links %s; add %q to [shares.%s] exclude", star, tilde(dir), name, tilde(p), base, star))
				continue
			}
			switch owner, ok := claimed[p]; {
			case !ok:
				claimed[p] = name
			case owner == name:
				problems = append(problems, fmt.Sprintf("[shares.%s] lists %s twice", name, tilde(p)))
			default:
				problems = append(problems, fmt.Sprintf("[shares.%s] and [shares.%s] both link %s; one path takes one share", owner, name, tilde(p)))
			}
		}
	}
	// No link lies under another link: the outer one is a symlink into a
	// source, so apply would write the inner one inside that source. This
	// compares the configured paths as text; it resolves no symlinked parent
	// and folds no case, since `kennel env` loads the config on every cd.
	linker := func(q string) (string, bool) {
		if o, ok := claimed[q]; ok {
			return o, true
		}
		return starClaim(q)
	}
	// nested walks from start up to the root and reports the first path some
	// share links: what lies on that path, or inside it.
	nested := func(name, what, start string, self bool) {
		for q := start; ; q = filepath.Dir(q) {
			if o, ok := linker(q); ok {
				switch {
				case o == name:
					problems = append(problems, fmt.Sprintf("[shares.%s] %s inside its own link %s", name, what, tilde(q)))
				case self && q == start:
					problems = append(problems, fmt.Sprintf("[shares.%s] %s, which [shares.%s] links", name, what, o))
				default:
					problems = append(problems, fmt.Sprintf("[shares.%s] %s inside %s, which [shares.%s] links", name, what, tilde(q), o))
				}
				return
			}
			if filepath.Dir(q) == q {
				return
			}
		}
	}
	for p, name := range claimed {
		nested(name, "links "+tilde(p), filepath.Dir(p), false)
	}
	for into, name := range stars {
		nested(name, "links every entry into "+tilde(into), into, true)
	}
	if _, ok := cfg.Tools["claude"]; !ok && (cfg.Hooks.Codex || cfg.Hooks.Pi) {
		problems = append(problems, "[hooks] needs a [tools.claude] block: Claude's settings.json and hooks/ live in its base")
	}
	if _, ok := cfg.Tools["codex"]; !ok && cfg.Hooks.Codex {
		problems = append(problems, "[hooks] codex = true needs a [tools.codex] block: hooks.json lives in its base")
	}
	var envProblems []string
	cfg.Env, envProblems = buildProfileEnv(raw.Env, cfg.Profiles)
	problems = append(problems, envProblems...)
	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, fmt.Errorf("%s:\n  %s", path, strings.Join(problems, "\n  "))
	}
	return cfg, nil
}

// sharedItems is the list of base items a profile's home for tool links to:
// the profile's own list when it has one (own is then true), else the tool's.
func (c *Config) sharedItems(prof, tool string) (items []string, own bool) {
	if items, ok := c.Shared[prof][tool]; ok {
		return items, true
	}
	return c.Tools[tool].Shared, false
}

func (c *Config) toolNames() []string {
	names := make([]string, 0, len(c.Tools))
	for n := range c.Tools {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (c *Config) profileNames() []string {
	names := make([]string, 0, len(c.Profiles))
	for n := range c.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (c *Config) shareNames() []string {
	names := make([]string, 0, len(c.Shares))
	for n := range c.Shares {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// entries lists the names a folder share links: Items, or for items = "*"
// every entry of Source but dotfiles and Exclude, read now so an entry added
// to source is linked on the next run. It errors when Source is no readable
// folder.
func (s *Share) entries() ([]string, error) {
	if !s.All {
		return s.Items, nil
	}
	des, err := os.ReadDir(s.Source)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range des {
		if n := e.Name(); !strings.HasPrefix(n, ".") && !slices.Contains(s.Exclude, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// rawBuild is one [builds] value: a recipe name, or { recipe = "...", marks = true }.
type rawBuild struct {
	Recipe string
	Marks  bool
}

func (b *rawBuild) UnmarshalTOML(data any) error {
	switch v := data.(type) {
	case string:
		b.Recipe = v
	case map[string]any:
		for k, val := range v {
			switch k {
			case "recipe":
				b.Recipe, _ = val.(string)
			case "marks":
				b.Marks, _ = val.(bool)
			default:
				return fmt.Errorf("[builds] has no setting %q; settings are recipe and marks", k)
			}
		}
	default:
		return fmt.Errorf("[builds] values are a recipe name or { recipe = \"...\", marks = true }")
	}
	return nil
}
