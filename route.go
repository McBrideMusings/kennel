package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const routeUsage = `usage: kennel route <profile> [<path>] [tool...] [<end>]   route a path, or this folder's repo
       kennel route --clear [<path>]                        remove the assignment on that one directory
       kennel route [--all]                                 what this directory gets, or every assignment`

// cmdRoute is the whole routing function: with a profile it assigns, with
// --clear it removes, with nothing it shows what this directory gets, and with
// --all it lists every assignment.
func cmdRoute(cfg *Config, args []string) int {
	switch {
	case len(args) == 0:
		return cmdWhich(cfg, ".")
	case args[0] == "--all":
		if len(args) != 1 {
			return failf("--all takes no other word\n%s", routeUsage)
		}
		return routeList(cfg)
	case args[0] == "--clear":
		if len(args) > 2 {
			return failf("--clear takes one path\n%s", routeUsage)
		}
		path := ""
		if len(args) == 2 {
			path = args[1]
		}
		return routeClear(cfg, path)
	}
	r, err := parseRouteArgs(cfg, args)
	if err != nil {
		return failf("%v\n%s", err, routeUsage)
	}
	path := r.path
	if path == "" {
		if path, err = defaultRoutePath(); err != nil {
			return failf("%v", err)
		}
	} else if path, err = normalizeRoutePath(path); err != nil {
		return failf("%v", err)
	}
	return addRoute(cfg, path, r)
}

// defaultRoutePath is the folder an assignment with no path lands on: the main
// repo's root inside a repo or linked worktree, else the folder itself.
func defaultRoutePath() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return tilde(matchDir(dir)), nil
}

// routeArgs is what an assignment reads: the profile, the path when one is
// given, the tools it routes, and its end ("" for none).
type routeArgs struct {
	profile string
	path    string
	tools   []string
	end     string
}

// parseRouteArgs reads `<profile> [<path>] [tool...] [<end>]`. The profile is
// the first word. A path starts with /, ~ or . so no tool name reads as one.
// The last word may be an end time (`3h`, `wed`); no end means permanent.
func parseRouteArgs(cfg *Config, args []string) (routeArgs, error) {
	var r routeArgs
	for _, a := range args {
		if strings.HasPrefix(a, "-") && a != "-" {
			return r, fmt.Errorf("unknown flag %s", a)
		}
	}
	if len(args) == 0 {
		return r, fmt.Errorf("no profile given")
	}
	r.profile = args[0]
	if _, ok := cfg.Profiles[r.profile]; !ok {
		return r, fmt.Errorf("no [profiles.%s] in %s (profiles: %s)", r.profile, cfg.Path, strings.Join(cfg.profileNames(), ", "))
	}
	rest := args[1:]
	if len(rest) > 0 && isPathArg(rest[0]) {
		r.path, rest = rest[0], rest[1:]
	}
	for i, a := range rest {
		if isPathArg(a) {
			return r, fmt.Errorf("put the path right after the profile, and give it once")
		}
		if _, ok := cfg.Tools[a]; ok {
			if !slices.Contains(r.tools, a) {
				r.tools = append(r.tools, a)
			}
			continue
		}
		if i == len(rest)-1 {
			if _, err := parseWhen(a, clock()); err == nil {
				r.end = a
				continue
			}
		}
		if fi, err := os.Stat(a); err == nil && fi.IsDir() {
			return r, fmt.Errorf("%q is not a tool; to route that folder, write ./%s", a, a)
		}
		return r, fmt.Errorf("%q is not a tool or an end time (tools: %s; end: %s)", a, strings.Join(cfg.toolNames(), ", "), whenHelp)
	}
	return r, nil
}

func isPathArg(a string) bool {
	return a == "." || a == "~" || strings.HasPrefix(a, "/") || strings.HasPrefix(a, "~/") || strings.HasPrefix(a, "./") || strings.HasPrefix(a, "../") || a == ".."
}

// untilText is the end of a route as the commands print it.
func untilText(expires string) string {
	if t, ok := expiryTime(expires); ok {
		return " (until " + t.Local().Format("2006-01-02 15:04 MST") + ")"
	}
	return " (permanent)"
}

// addRoute writes the assignment r asks for at path. A directory holds one
// assignment per tool: every row already at path gives up the tools the new
// row names, and an assignment naming no tool takes the whole directory.
func addRoute(cfg *Config, path string, r routeArgs) int {
	lines, err := readRoutes()
	if err != nil {
		return failf("%v", err)
	}
	tools := r.tools
	if len(tools) == len(cfg.toolNames()) {
		tools = nil
	}
	row := routeLine{path: path, profile: r.profile, tools: tools}
	if r.end != "" {
		t, err := parseWhen(r.end, clock())
		if err != nil {
			return failf("%v", err)
		}
		row.expires = t.UTC().Format(time.RFC3339)
	}
	if lines == nil {
		for _, h := range strings.Split(strings.TrimRight(routesHeader, "\n"), "\n") {
			lines = append(lines, routeLine{raw: h})
		}
	}
	var kept []routeLine
	for _, l := range lines {
		if !l.isRoute() || !samePath(l.path, path) {
			kept = append(kept, l)
			continue
		}
		logf("route replaced: %s -> %s", l.format(), row.format())
		for _, one := range perTool(cfg, l) {
			if row.routes(one.tools[0]) {
				fmt.Printf("Replaced: %s\n", one.format())
			}
		}
		var left []string
		for _, t := range l.effectiveTools(cfg) {
			if !row.routes(t) {
				left = append(left, t)
			}
		}
		if len(left) > 0 {
			l.tools = left
			kept = append(kept, l)
		}
	}
	if err := writeRoutes(append(kept, row)); err != nil {
		return failf("%v", err)
	}
	logf("route added: %s", row.format())
	for _, one := range perTool(cfg, row) {
		fmt.Printf("Added: %s%s\n", one.format(), untilText(one.expires))
	}
	return 0
}

// perTool splits a row into one per tool it routes, which is how the commands
// that change routes and the listing print it. With no tools configured it is the row itself.
func perTool(cfg *Config, l routeLine) []routeLine {
	var out []routeLine
	for _, t := range l.effectiveTools(cfg) {
		one := l
		one.tools = []string{t}
		out = append(out, one)
	}
	if out == nil {
		out = []routeLine{l}
	}
	return out
}

// routeClear removes every row at one directory (the default path when none is
// given). A directory with no row of its own removes nothing: the error names
// the row above it that supplies the profile, with the line that clears that.
func routeClear(cfg *Config, p string) int {
	var path string
	var err error
	if p == "" {
		path, err = defaultRoutePath()
	} else {
		path, err = normalizeRoutePath(p)
	}
	if err != nil {
		return failf("%v", err)
	}
	lines, err := readRoutes()
	if err != nil {
		return failf("%v", err)
	}
	var kept []routeLine
	removed := 0
	for _, l := range lines {
		// Compare the path field only, so a profile name can't match.
		if l.isRoute() && samePath(l.path, path) {
			logf("route removed: %s", l.format())
			for _, one := range perTool(cfg, l) {
				fmt.Printf("Cleared: %s\n", one.format())
			}
			removed++
			continue
		}
		kept = append(kept, l)
	}
	if removed == 0 {
		supplier := ""
		for _, l := range resolveRows(cfg, lines, expand(path), cfg.toolNames()...) {
			supplier = l.path
		}
		if supplier != "" {
			return failf("no assignment on %s; %s supplies its profile: kennel route --clear %s", path, supplier, supplier)
		}
		return failf("no assignment on %s, and no folder above it has one", path)
	}
	if err := writeRoutes(kept); err != nil {
		return failf("%v", err)
	}
	return 0
}

// routeList prints every assignment, one line per tool.
func routeList(cfg *Config) int {
	lines, err := readRoutes()
	if err != nil {
		return failf("%v", err)
	}
	now := clock()
	fmt.Printf("Routes (%s):\n", tilde(routesPath()))
	any := false
	for _, l := range lines {
		if l.bad != "" {
			fmt.Printf("  [IGNORED — unreadable] %s\n", l.bad)
		}
		if !l.isRoute() {
			continue
		}
		any = true
		status := ""
		if l.expires != "" {
			t, _ := expiryTime(l.expires)
			if l.expired(now) {
				status = " [EXPIRED " + t.Local().Format("2006-01-02 15:04") + " — dropped on the next cd]"
			} else {
				status = " [until " + t.Local().Format("2006-01-02 15:04") + "]"
			}
		}
		if _, ok := cfg.Profiles[l.profile]; !ok {
			status = " [IGNORED — no such profile]" + status
		}
		for _, one := range perTool(cfg, l) {
			shown, note := one.profile, status
			if len(one.tools) > 0 {
				shown += " (" + one.tools[0] + ")"
			}
			if unknown := unknownTools(cfg, one); len(unknown) > 0 {
				note = " [IGNORED for " + unknown[0] + " — no such tool]" + note
			}
			fmt.Printf("  %-45s → %s%s\n", one.path, shown, note)
		}
	}
	if !any {
		fmt.Println("  (none)")
	}
	return 0
}

// unknownTools lists the tools a row names that config.toml has no block for.
func unknownTools(cfg *Config, l routeLine) []string {
	var out []string
	for _, t := range l.tools {
		if _, ok := cfg.Tools[t]; !ok {
			out = append(out, t)
		}
	}
	return out
}

// cmdWhich prints what dir gets: the profile, each tool's variable, and the
// rows that gave them.
func cmdWhich(cfg *Config, dir string) int {
	abs, err := filepath.Abs(expand(dir))
	if err != nil {
		return failf("%v", err)
	}
	lines, err := readRoutes()
	if err != nil {
		return failf("%v", err)
	}
	routed := resolve(cfg, lines, abs)
	fmt.Printf("profile\t%s\n", routedProfiles(cfg, routed))
	for _, name := range cfg.toolNames() {
		t := cfg.Tools[name]
		if h := cfg.Profiles[routed[name]][name]; h != "" {
			fmt.Printf("%s\t%s=%s\n", name, t.Env, h)
		} else {
			fmt.Printf("%s\t%s unset (default home)\n", name, t.Env)
		}
	}
	if sum := envSummary(cfg, routed); sum != "" {
		fmt.Printf("env\t%s\n", sum)
	}
	var why []string
	for _, l := range resolveRows(cfg, lines, matchDir(abs), cfg.toolNames()...) {
		line := fmt.Sprintf("%s → %s%s", l.path, l.profile, untilText(l.expires))
		if !slices.Contains(why, line) {
			why = append(why, line)
		}
	}
	slices.Sort(why)
	for _, w := range why {
		fmt.Printf("route\t%s\n", w)
	}
	return 0
}

// routedProfiles names the one profile every tool gets, or each tool's when
// they differ.
func routedProfiles(cfg *Config, routed map[string]string) string {
	shown := func(p string) string {
		if p == "" {
			return "(no route)"
		}
		return p
	}
	names := cfg.toolNames()
	var parts []string
	same := true
	for _, name := range names {
		parts = append(parts, name+"="+shown(routed[name]))
		same = same && routed[name] == routed[names[0]]
	}
	if same && len(names) > 0 {
		return shown(routed[names[0]])
	}
	return strings.Join(parts, " ")
}
