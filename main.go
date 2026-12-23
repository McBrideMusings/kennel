// kennel routes directories to named profiles for coding-agent CLIs
// (Claude Code, Codex, ...). A profile gives each tool its own home directory,
// so a directory under ~/Work starts `claude` and `codex` logged into the work
// accounts. A zsh, bash or fish hook exports each tool's home variable on every cd.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const usage = `kennel — route directories to coding-agent profiles

  kennel route work 3h                     this repo uses the work profile for 3 hours
  kennel route --clear                     remove this repo's assignment
  kennel doctor --fix                      create what config asks for, then check everything

  kennel route <profile> [<path>] [tool...] [<end>]
                                           route a path, or this folder's repo (permanent unless given an end)
  kennel route [--all]                     what this folder gets and why, or every assignment
  kennel route --clear [<path>]            remove the assignment on one directory
  kennel profile [--json]                  each profile and the folder it uses for each tool
  kennel profile add|set|rm                create, change or delete a profile in config.toml
  kennel status                            this folder's route, the vault's sync state, doctor's problem count
  kennel doctor [--fix] [--json]           check, or fix then check, this machine against the config
  kennel share add|rm|undo|prune           cross-tool links in [shares]
  kennel vault ls|add|install|rm|sync|...  the synced skills, snippets and hooks
  kennel build                             write each [builds] file from its vault recipe
  kennel context [list] | rex-place        session-start text per runtime environment (Rex, Wheel)
  kennel harness show|recent|compat        what Claude, Codex or pi gets in a scope, and what each supports
  kennel shell <sh>                        the shell hook
  kennel help all                          every command and flag
  kennel help config                       the config file format
`

const usageAll = `kennel — every command

  kennel route <profile> [<path>] [tool...] [<end>]
                                           route a path, or this folder's repo or the folder, until <end>
                                           or for good when none is given; the path / is every folder
                                           with no route of its own. A directory holds one assignment
                                           per tool: a new one replaces the old.
  kennel route --clear [<path>]            remove every assignment on that one directory (never a parent's)
  kennel route                             the profile and homes this directory gets, and the rows that give them
  kennel route --all                       every assignment
  kennel profile                           each profile and the folder it uses for each tool
  kennel profile add <name> <tool>=<folder>...
                                           add a [profiles.<name>] table to config.toml
  kennel profile set <name> <tool> <folder>
                                           set one tool's folder in a profile
  kennel profile rm <name>                 delete a profile's table
  kennel status                            this directory's route, the vault's sync state and doctor's problem count
  kennel share undo|prune [share [item]]   remove the cross-tool links in [shares], or only orphans
  kennel share add|rm <share> <item>... | --link <path>...
                                           add or remove a share's items or links and their links
  kennel hook list                         every Claude hook, its tag, and whether it reaches Codex and pi
  kennel context [list]                    each [contexts] entry (Rex, Wheel, ...) and whether this shell is in it
  kennel context rex-place [block] [--json]
                                           a Rex pane's window, neighbour, side, ratio and label, and the command that recreates it there
  kennel doctor [--fix] [--json]           check config, links, shares, kennel's hook files, the vault, routes
                                           and this shell; --fix first creates what is missing (never deletes)
  kennel build                             write each [builds] file from its vault recipe; a hand-edited
                                           file goes to the Trash first
  kennel vault add <path> [--kind statusline|hook|recipe]
                                           move a skill folder, snippet, script or recipe into the vault, link it back
  kennel vault install <item> <claude|codex|pi> [--profile <name> | --tool] [--project <dir>]
                                           install a vault item into a profile's folder (the personal profile by
                                           default), or every profile of the tool with --tool
  kennel vault rm <item>                   remove a vault item no link points at
  kennel vault copy <item> <path>          copy a vault item into a project, recorded in [copied]
  kennel vault update <path>               bring a recorded copy to the item's last commit
  kennel vault unlink <path>               replace a link to a vault item with a recorded copy
  kennel vault ls [--json]                 the vault's skills and snippets, and each copy's state
  kennel vault venv <skill> | --build      a skill's venv folder and state; build the venvs not current
  kennel vault log <item>                  a vault skill or snippet's commits
  kennel vault show <item>[@<rev>]         a vault item's files at a commit
  kennel vault file log <path> [--json]    the commits that touched a file
  kennel vault file show <path>[@<rev>]    a file's text now or at a commit
  kennel vault commit --session <id> --harness <h> <file>
                                           commit one vault file an agent edited
  kennel vault sync                        merge with [vault] home and push; conflicts go to .conflicts/<host>/
  kennel harness show <skills|guidance|permissions|hooks|mcp|statusline> [--scope global|<dir>] [--harness claude|codex|pi] [--json]
                                           what one harness gets globally or in a project
  kennel harness recent [--json]           the directories Claude sessions ran in, newest first
  kennel harness compat [--json]           what kennel does with each syncable element in Claude, Codex and pi
  kennel shell zsh|bash|fish               the hook ~/.zshrc, ~/.bashrc or config.fish evaluates
  kennel help [config|all]                 the config file format, or this list

Called by shells, hooks and harnesses, not typed:
  kennel env [fish]                        shell commands that set the variables for $PWD (the cd hook)
  kennel hook codex|pi -- <command>        run one Claude hook on that tool's payload
  kennel hook list codex|pi                the hooks that tool's generated file runs, as JSON (pi's extension reads it)
  kennel hook context                      the SessionStart hook: inject every matching context's text
  kennel hook vault                        the edit hook: commit the vault file a PostToolUse payload names
  kennel mcp                               the harness app as a stdio MCP server

  end: ` + whenHelp + `
`

const configHelp = `Config: ~/.config/kennel/config.toml (KENNEL_CONFIG_DIR moves the directory)

  [tools.claude]
  # env = "CLAUDE_CONFIG_DIR"   built in for claude, codex and pi; set it to override
  base   = "~/.claude"          # the home every profile's shared items link to
  shared = ["skills", "CLAUDE.md", "settings.json"]

  [tools.codex]
  base   = "~/.codex"
  shared = ["skills", "AGENTS.md", "config.toml"]

  [profiles.personal]           # no homes: every tool uses its own default

  [profiles.work]
  claude = "~/.claude-work"     # links the tool's shared items
  codex  = { home = "~/.codex-work", shared = ["skills"] }   # its own list instead

  [shares.instructions]         # optional: one real file, linked from each path
  source = "~/.claude/AGENTS.md"
  links  = ["~/.codex/AGENTS.md", "~/.pi/agent/AGENTS.md"]

  [shares.skills]               # optional: one folder link per named item
  source = "~/.claude/skills"
  into   = "~/.agents/skills"
  items  = ["diagnose", "research"]   # or "*": every entry in source
  # exclude = ["grill-me"]      # with items = "*": entries not to link

  [copied]                      # written by kennel vault copy and update
  "~/Projects/app/.claude/skills/recomp" = "vault:skills/recomp@3f2a9c1d0e4b7a6f5e8d9c0b1a2f3e4d5c6b7a8f"

  [builds]                      # optional: real files kennel build writes from vault recipes
  "~/.claude/CLAUDE.md" = "recipes/agent.md"   # text lines as written, @snippets/<name>.md lines inlined

  [hooks]                       # optional: run Claude's tagged hooks elsewhere
  codex = true                  # rewrite ~/.codex/hooks.json entries into ~/.claude/hooks
  pi    = true                  # write ~/.pi/agent/extensions/kennel-hooks.ts

  [contexts.rex]                # optional: overrides the built-in rex and wheel entries
  detect = '[ "$TERM_PROGRAM" = rex ]'   # /bin/sh; exit 0 means the session runs inside it
  text   = "..."                # injected at session start; or file = "contexts/rex.md"
                                # (relative to this folder); text = "" turns one off

A hook script reaches Codex and pi only with a "# kennel-hook: portable" or
"# kennel-hook: adapter" line in its first 20 lines.

A tool missing from a profile gets its variable unset, so it uses its default
home. Claude, Codex and pi have built-in variables; any other tool needs env = "...".
Routes live beside the config in ~/.config/kennel/routes.
`

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		args = []string{"status"}
	}
	switch args[0] {
	case "help", "-h", "--help":
		switch {
		case len(args) > 1 && args[1] == "config":
			fmt.Print(configHelp)
		case len(args) > 1 && args[1] == "all":
			fmt.Print(usageAll)
		default:
			fmt.Print(usage)
		}
		return 0
	case "hook":
		return cmdHook(args[1:])
	case "vault":
		return cmdVault(args[1:])
	case "mcp":
		return cmdMCP(args[1:])
	case "context":
		return cmdContext(args[1:])
	case "shell":
		if len(args) != 2 || (args[1] != "zsh" && args[1] != "bash" && args[1] != "fish") {
			return failf("usage: kennel shell zsh|bash|fish")
		}
		return cmdShell(args[1])
	}

	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	switch args[0] {
	case "env":
		if len(args) > 2 || (len(args) == 2 && args[1] != "fish") {
			return failf("usage: kennel env [fish]")
		}
		return cmdEnv(cfg, len(args) == 2)
	case "route":
		return cmdRoute(cfg, args[1:])
	case "profile":
		return cmdProfile(cfg, args[1:])
	case "status":
		return cmdStatus(cfg, args[1:])
	case "share":
		if len(args) < 2 {
			return failf(shareUsage)
		}
		if args[1] == "add" || args[1] == "rm" {
			return cmdShareEdit(cfg, args[1], args[2:])
		}
		return cmdShare(cfg, args[1], args[2:])
	case "harness":
		return cmdHarness(cfg, args[1:])
	case "doctor":
		return cmdDoctor(cfg, args[1:])
	case "build":
		return cmdBuild(cfg, args[1:])
	}
	return unknownCommand(args[0])
}

// commands are the top-level words run accepts, for typo suggestions.
var commands = []string{"route", "profile", "status", "doctor", "share", "vault",
	"context", "harness", "shell", "help", "env", "hook", "mcp", "build"}

// unknownCommand names the nearest command and runs nothing.
func unknownCommand(word string) int {
	best, dist := "", 3
	for _, c := range commands {
		if d := editDistance(word, c); d < dist {
			best, dist = c, d
		}
	}
	if best != "" {
		failf("unknown command %q; did you mean `kennel %s`? (`kennel help` lists them)", word, best)
		return 2
	}
	fmt.Fprint(os.Stderr, usage)
	return 2
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// cmdShell prints the hook for one shell. It calls this binary by absolute
// path so the hook works before PATH is set up and in shells that change PATH.
// Each hook also wraps kennel so a route change applies at once. The wrapper
// repeats the env call rather than calling the hook function: the Claude Code
// Bash tool's shell snapshot keeps kennel() but drops underscore-prefixed
// functions.
func cmdShell(shell string) int {
	exe, err := selfPath()
	if err != nil {
		return failf("%v", err)
	}
	switch shell {
	case "zsh":
		fmt.Printf(`_kennel_apply() { eval "$(%[1]s env)" }
kennel() { %[1]s "$@"; local rc=$?; eval "$(%[1]s env)"; return $rc }
autoload -Uz add-zsh-hook
add-zsh-hook chpwd _kennel_apply
_kennel_apply
`, shellQuote(exe))
	case "bash":
		// bash has no chpwd hook. Like mise, wrap cd, pushd and popd, so
		// `cd dir && claude` and shells that never print a prompt get the
		// route; an existing function of that name is left alone. Like direnv,
		// also run from PROMPT_COMMAND (a string, or an array in bash 5.1+) to
		// catch any other directory change. Both run kennel env only when $PWD
		// changed. The wrappers inline the check, as kennel() does, because the
		// Claude Code snapshot drops _kennel_hook.
		q := shellQuote(exe)
		apply := fmt.Sprintf(`if [[ "$PWD" != "${_KENNEL_PWD-}" ]]; then _KENNEL_PWD=$PWD; eval "$(%s env)"; fi`, q)
		fmt.Printf("_kennel_hook() { local rc=$?; %s; return $rc; }\n", apply)
		for _, c := range []string{"cd", "pushd", "popd"} {
			fmt.Printf("declare -F %[1]s >/dev/null || %[1]s() { builtin %[1]s \"$@\" || return; %[2]s; }\n", c, apply)
		}
		fmt.Printf(`kennel() { %[1]s "$@"; local rc=$?; eval "$(%[1]s env)"; return $rc; }
if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
  if [[ " ${PROMPT_COMMAND[*]} " != *" _kennel_hook "* ]]; then
    PROMPT_COMMAND=(_kennel_hook "${PROMPT_COMMAND[@]}")
  fi
elif [[ ";${PROMPT_COMMAND-};" != *";_kennel_hook;"* ]]; then
  PROMPT_COMMAND="_kennel_hook${PROMPT_COMMAND:+;$PROMPT_COMMAND}"
fi
_kennel_hook
`, q)
	case "fish":
		// fish sets $PWD on every directory change, so --on-variable PWD is
		// its chpwd. fish cannot read export/unset lines; kennel env fish
		// prints set -gx and set -e.
		fmt.Printf(`function __kennel_apply --on-variable PWD
    %[1]s env fish | source
end
function kennel
    %[1]s $argv
    set -l rc $status
    %[1]s env fish | source
    return $rc
end
__kennel_apply
`, fishQuote(exe))
	}
	return 0
}

// cmdEnv prints the commands that set each tool's variable for $PWD: export
// and unset lines for zsh and bash, set -gx and set -e lines for fish.
func cmdEnv(cfg *Config, fish bool) int {
	if _, err := dropExpired(); err != nil {
		return failf("%v", err)
	}
	lines, err := readRoutes()
	if err != nil {
		return failf("%v", err)
	}
	dir, err := os.Getwd()
	if err != nil {
		return failf("%v", err)
	}
	routed := resolve(cfg, lines, dir)
	for _, name := range cfg.toolNames() {
		env := cfg.Tools[name].Env
		h := cfg.Profiles[routed[name]][name]
		switch {
		case fish && h != "":
			fmt.Printf("set -gx %s %s\n", env, fishQuote(h))
		case fish:
			fmt.Printf("set -e %s\n", env)
		case h != "":
			fmt.Printf("export %s=%s\n", env, shellQuote(h))
		default:
			fmt.Printf("unset %s\n", env)
		}
	}
	envLines(cfg, routed, fish)
	return 0
}

// doctorVault reports how the vault stands without the network, the vault
// lock or a sweep, and creates no vault: home and ahead/behind, each conflict
// copy and each link to an item the vault no longer holds, with its fix.
func doctorVault(cfg *Config, r *doctorReport) {
	note := r.note
	v := vaultAt()
	if _, err := os.Stat(filepath.Join(v.gitDir, "HEAD")); err != nil {
		r.info("no vault yet at %s", tilde(v.dir))
		return
	}
	remote, err := vaultRemote()
	if err != nil {
		note(false, "%v", err)
		return
	}
	v.remote = remote
	st := v.state(cfg)
	switch {
	case remote == "":
		note(true, "no [vault] home: this vault never syncs")
	case !st.Synced:
		note(true, "home %s: never synced, %d local commits; `kennel vault sync` sends them", remote, st.Ahead)
	case st.Ahead > 0 || st.Behind > 0:
		note(true, "home %s: %d ahead, %d behind as of the last sync; `kennel vault sync` evens them", remote, st.Ahead, st.Behind)
	default:
		note(true, "home %s: even as of the last sync", remote)
	}
	for _, c := range st.Conflicts {
		// .conflicts/<host>/<path>[.N]: the file it lost to is <path> in the vault
		parts := strings.SplitN(c, "/", 3)
		file := c
		if len(parts) == 3 {
			file = parts[2]
		}
		if ext := filepath.Ext(file); len(ext) > 1 && strings.Trim(ext[1:], "0123456789") == "" {
			if _, err := os.Lstat(filepath.Join(v.dir, strings.TrimSuffix(file, ext))); err == nil {
				file = strings.TrimSuffix(file, ext)
			}
		}
		note(false, "conflict copy %s is this machine's side of %s; keep what you want in %s, then delete the copy", tilde(filepath.Join(v.dir, c)), file, tilde(filepath.Join(v.dir, file)))
	}
	for _, l := range st.Dangling {
		note(false, "%s", danglingText(l))
	}
	doctorVenvs(v, cfg, note)
}

// doctorReport collects doctor's checks by section, printed as text or JSON.
type doctorReport struct {
	Problems int             `json:"problems"`
	Sections []doctorSection `json:"sections"`
}

type doctorSection struct {
	Name   string        `json:"name"`
	Checks []doctorCheck `json:"checks"`
}

// doctorCheck is one line; Info marks a line that is neither a pass nor a
// failure, such as "no [shares] in the config".
type doctorCheck struct {
	OK   bool   `json:"ok"`
	Info bool   `json:"info,omitempty"`
	Text string `json:"text"`
}

func (r *doctorReport) section(name string) {
	r.Sections = append(r.Sections, doctorSection{Name: name, Checks: []doctorCheck{}})
}

func (r *doctorReport) note(ok bool, format string, a ...any) {
	if !ok {
		r.Problems++
	}
	s := &r.Sections[len(r.Sections)-1]
	s.Checks = append(s.Checks, doctorCheck{OK: ok, Text: fmt.Sprintf(format, a...)})
}

// info is a line that is neither a pass nor a failure.
func (r *doctorReport) info(format string, a ...any) {
	s := &r.Sections[len(r.Sections)-1]
	s.Checks = append(s.Checks, doctorCheck{OK: true, Info: true, Text: fmt.Sprintf(format, a...)})
}

const doctorUsage = "usage: kennel doctor [--fix] [--json]"

// cmdDoctor checks the config, links, shares, kennel's hook files, the
// vault, routes and this shell. --fix first makes every safe create the
// checks would ask for (profile homes and links, share links, kennel's hook
// files and skill), never moving or deleting anything, then checks again.
func cmdDoctor(cfg *Config, args []string) int {
	fix, asJSON := false, false
	for _, a := range args {
		switch a {
		case "--fix":
			fix = true
		case "--json":
			asJSON = true
		default:
			return failf("%q is not a doctor flag; %s", a, doctorUsage)
		}
	}
	if fix {
		doctorFix(cfg)
	}
	r := doctorChecks(cfg, true)
	if asJSON {
		b, _ := json.MarshalIndent(r, "", "  ")
		fmt.Println(string(b))
	} else {
		for _, s := range r.Sections {
			fmt.Println(s.Name)
			for _, c := range s.Checks {
				mark := "ok  "
				if c.Info {
					fmt.Printf("      (%s)\n", c.Text)
					continue
				}
				if !c.OK {
					mark = "FAIL"
				}
				fmt.Printf("%s  %s\n", mark, c.Text)
			}
		}
	}
	if r.Problems > 0 {
		fmt.Fprintf(os.Stderr, "kennel: %d problem(s)\n", r.Problems)
		return 1
	}
	return 0
}

// fixing is set while doctor --fix runs its fixers.
var fixing bool

// confirm is where a write prints its confirmation line: stdout for link,
// share apply and setup apply, stderr under doctor --fix, whose stdout is
// the report.
func confirm() io.Writer {
	if fixing {
		return os.Stderr
	}
	return os.Stdout
}

// doctorFix runs every fixer; what one cannot fix shows in the checks after.
func doctorFix(cfg *Config) {
	fixing = true
	defer func() { fixing = false }()
	if v, err := openVault(); err == nil {
		materializeUnshared(cfg, v)
		if next, err := loadConfig(); err == nil {
			*cfg = *next
		}
		linkProfiles(cfg, "")
		syncInstalls(cfg, v)
	} else {
		linkProfiles(cfg, "")
	}
	if len(cfg.Shares) > 0 {
		applyShares(cfg, nil)
	}
	if exe, err := selfPath(); err != nil {
		failf("%v", err)
	} else if outs, _, err := planSetup(cfg, exe); err != nil {
		failf("%v", err)
	} else {
		writeSetup(cfg, outs)
	}
	if len(cfg.Builds) > 0 {
		if v, err := openVault(); err != nil {
			failf("%v", err)
		} else {
			for _, r := range v.runBuilds(cfg, false) {
				fmt.Fprintln(confirm(), buildLine(r))
			}
		}
	}
	if remote, err := vaultRemote(); err == nil && remote != "" {
		if v, err := openVault(); err != nil {
			failf("%v", err)
		} else {
			v.permissionsAfterSync(cfg, func(s string) { fmt.Fprintln(confirm(), s) })
		}
	}
}

// doctorChecks runs every check; trust adds the Codex hook-trust check, which
// starts codex.
func doctorChecks(cfg *Config, trust bool) *doctorReport {
	r := &doctorReport{}
	note := r.note

	r.section("Config " + tilde(cfg.Path))
	for _, name := range cfg.toolNames() {
		t := cfg.Tools[name]
		missing := ""
		if _, err := os.Stat(t.Base); err != nil {
			missing = " (missing)"
		}
		note(missing == "", "%s: variable %s (%s), base %s%s", name, t.Env, t.EnvSource, tilde(t.Base), missing)
	}

	r.section("Symlinks")
	checks := append(checkPairs(profilePairs(cfg, "")), unsharedChecks(cfg, "")...)
	if len(checks) == 0 {
		r.info("no profile has a home of its own")
	}
	for _, c := range checks {
		note(c.state == linkOK, "%s %s", c.label, c.describe())
	}

	r.section("Shares")
	shares := checkPairs(sharePairs(cfg))
	if len(shares) == 0 {
		r.info("no [shares] in the config")
	}
	rec, err := readRecord()
	switch {
	case os.IsNotExist(err):
		r.info("no share link recorded yet in %s", tilde(recordPath()))
	case err != nil:
		r.info("the links record cannot be read, so links that left config.toml go unseen: %v", err)
	}
	recorded, _ := recordedOrphans(cfg, rec)
	for _, c := range append(append(shares, orphanChecks(cfg)...), recorded...) {
		note(c.state == linkOK, "%s %s", c.label, c.describe())
	}

	r.section("Installs")
	if len(cfg.Installed) == 0 {
		r.info("no vault item is recorded as installed in a profile ([installed])")
	} else if v, err := openVault(); err != nil {
		note(false, "%v", err)
	} else {
		miss := missingInstalls(cfg, v)
		note(len(miss) == 0, "%d recorded item(s) are linked into every home they name", len(cfg.Installed))
		for _, m := range miss {
			note(false, "%s; run `kennel doctor --fix`", m)
		}
	}

	r.section("Setup")
	if exe, err := selfPath(); err != nil {
		note(false, "%v", err)
	} else if outs, _, err := planSetup(cfg, exe); err != nil {
		note(false, "%v", err)
	} else {
		for _, o := range outs {
			state := "is current"
			switch {
			case o.Problem != "":
				state = o.Problem
			case o.changed():
				state = "is out of date; run `kennel doctor --fix`"
			}
			note(!o.changed() && o.Problem == "", "%s: %s %s", o.Target, tilde(o.Path), state)
		}
	}
	if trust {
		doctorCodexTrust(cfg, r)
	}

	r.section("Vault")
	doctorVault(cfg, r)

	r.section("Plugins")
	doctorPlugins(cfg, r)

	r.section("Builds")
	doctorBuilds(cfg, r)

	r.section("Permissions")
	doctorPermissions(cfg, r)

	r.section("Routes")
	lines, err := readRoutes()
	if err != nil {
		note(false, "%v", err)
	}
	for _, l := range lines {
		if l.bad != "" {
			note(false, "%s; the row is ignored", l.bad)
		}
		if l.isRoute() {
			if _, ok := cfg.Profiles[l.profile]; !ok {
				note(false, "%s names profile %q, which config.toml does not define; the row is ignored", l.path, l.profile)
			}
			for _, t := range unknownTools(cfg, l) {
				note(false, "%s names tool %q, which config.toml has no [tools.%s] for; that part is ignored", l.path, t, t)
			}
		}
	}

	r.section("This shell")
	dir, _ := os.Getwd()
	routed := resolve(cfg, lines, dir)
	before := r.Problems
	for _, name := range cfg.toolNames() {
		env, want := cfg.Tools[name].Env, cfg.Profiles[routed[name]][name]
		got, set := os.LookupEnv(env)
		shown := "unset"
		if set {
			shown = env + "=" + got
		}
		switch {
		case want == "":
			note(!set, "%s: %s; the route for %s wants it unset", name, shown, tilde(dir))
		default:
			note(got == want, "%s: %s; the route for %s wants %s", name, shown, tilde(dir), tilde(want))
		}
	}
	if r.Problems > before {
		r.info("a wrong variable here usually means %s", initHint(os.Getenv("SHELL")))
	}
	return r
}

// initHint names the rc file and hook line for the login shell in $SHELL.
func initHint(shell string) string {
	switch filepath.Base(shell) {
	case "bash":
		return "~/.bashrc does not run `eval \"$(kennel shell bash)\"`"
	case "fish":
		return "~/.config/fish/config.fish does not run `kennel shell fish | source`"
	}
	return "~/.zshrc does not run `eval \"$(kennel shell zsh)\"`"
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// fishQuote single-quotes s for fish, where \ and ' are the only escapes
// inside single quotes.
func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func failf(format string, a ...any) int {
	fmt.Fprintf(os.Stderr, "kennel: "+format+"\n", a...)
	return 1
}

func fatalf(format string, a ...any) { os.Exit(failf(format, a...)) }

// logf appends a timestamped line to ~/.local/state/kennel/kennel.log
// for every change kennel makes on disk. Logging never fails a command.
func logf(format string, a ...any) {
	dir := filepath.Join(home(), ".local", "state", "kennel")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "kennel.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, a...))
}
