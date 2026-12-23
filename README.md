# kennel

Routes directories to profiles for coding-agent CLIs. A profile gives each tool its own home
directory, and with it its own login, so `claude` and `codex` started anywhere under `~/Work`
use the work accounts while everything else uses the personal ones.

Each CLI reads its home from one environment variable, read once at startup:

| Tool | Variable | Default home |
| --- | --- | --- |
| Claude Code | `CLAUDE_CONFIG_DIR` | `~/.claude` |
| Codex | `CODEX_HOME` | `~/.codex` |
| Pi | `PI_CODING_AGENT_DIR` | `~/.pi/agent` |

A shell hook (zsh, bash or fish) runs `kennel env` on every `cd` and exports or unsets those
variables for the new directory, so a CLI started from that shell, or from anything it
launches, gets the right home. bash has no directory-change hook, so `kennel shell bash` wraps
`cd`, `pushd` and `popd` (leaving alone any you already define as functions) and checks
`$PWD` from `PROMPT_COMMAND` for every other way of changing directory.

## Install

```sh
go install github.com/McBrideMusings/kennel@latest   # or `go install .` in a checkout
echo 'command -v kennel >/dev/null && eval "$(kennel shell zsh)"' >> ~/.zshrc
# bash: echo 'command -v kennel >/dev/null && eval "$(kennel shell bash)"' >> ~/.bashrc
# fish: echo 'command -q kennel; and kennel shell fish | source' >> ~/.config/fish/config.fish
```

## Config

`~/.config/kennel/config.toml` (`KENNEL_CONFIG_DIR` moves the directory):

```toml
[tools.claude]
# env = "CLAUDE_CONFIG_DIR"   built in for claude, codex and pi; set it to override
base   = "~/.claude"
shared = ["projects", "sessions", "history.jsonl"]   # history and caches only

[tools.codex]
base   = "~/.codex"
shared = ["sessions", "history.jsonl"]

[profiles.personal]           # no homes: every tool uses its default

[profiles.work]
claude = "~/.claude-work"
codex  = { home = "~/.codex-work", shared = ["sessions"] }
```

- `base` and `shared` are required for every tool. `env` is required only for a tool
  kennel has no built-in variable for.
- A tool left out of a profile gets its variable unset, so it runs on its default home.
- A profile and its home are one thing: a folder per tool holding the login, settings, skills,
  hooks and instructions that profile uses. `kennel profile` prints each profile's folders.
- `shared` names items inside `base` that every profile home links back to it. Keep it to
  history and caches (Claude's `projects`, `sessions`, `todos`, `plans`, `history.jsonl`,
  `file-history`, `paste-cache`, `session-env`, `shell-snapshots`, `cache`, `backups`), so a
  conversation started under one profile can be resumed under another. `kennel doctor --fix`
  creates each profile home and links those items.
- Skills, hooks, agents, commands, plugins, `CLAUDE.md`, `settings.json` and the like are the
  profile's own, so a work profile can hold different ones. A profile home that still links one
  to the base (an older config listed it in `shared`) is reported as unshared; `doctor --fix`
  then replaces the link with a folder or file of its own, holding what the base held (links
  into the vault stay links), and records the vault items in `[installed]` for the whole tool.
  Nothing in the base changes.
- A profile's tool is a home path, which links the tool's `shared` items, or a table with
  `home` and its own `shared`, which replaces the tool's list for that home.

### Installing into profiles

`kennel vault install <item> claude` fills the `personal` profile only. `--profile work`
(repeatable) fills those profiles' homes instead, and `--tool` every profile's. The choice is
written to the `[installed]` table, one line per item:

```toml
[installed]
"skills/grill-me" = "claude codex/work"   # every claude profile, and codex's work profile
"hooks/guard.sh"  = "claude/work"
```

A target is `<tool>` (every profile of the tool, including ones added later) or
`<tool>/<profile>`. A new install of an item replaces that item's targets for the tool and
removes the vault links it had in the homes it left. `kennel doctor --fix` links each recorded
item into each home its targets reach; `kennel doctor` reports a missing link. The record is
per machine, in config.toml.

## Profile variables

An optional `[env.<profile>]` table gives a folder routed to that profile environment variables read from one
dotenv file, for example the account keys a profile's tools use:

```toml
[env.work]
file = "~/.claude-work/.env"
vars = ["CLOUDFLARE_API_TOKEN", "CLOUDFLARE_ACCOUNT_ID"]
```

- Only the names in `vars` are exported; the rest of the file stays out of the shell. A name the file lacks is left
  unset, and `kennel route` prints `name (missing from <file>)`. It never prints a value.
- The shell hook applies it on every `cd` with the home variables. Moving to a folder whose profile does not name a
  variable unsets it. `KENNEL_ENV_VARS` holds the names kennel exported, for that unset.
- The profile is the one the first tool (by name) is routed to; a route that names tools differently gives no
  variables beyond that tool's profile.

## Shares

An optional `[shares]` table links one tool's files into another tool's home. Nothing is
shared until you add an entry; with none, every `share` command does nothing.

```toml
[shares.instructions]          # a file share: one real file, linked from each path
source = "~/.claude/AGENTS.md"
links  = ["~/.codex/AGENTS.md", "~/.pi/agent/AGENTS.md"]

[shares.skills]                # a folder share: one link per named item
source = "~/.claude/skills"
into   = "~/.agents/skills"
items  = ["diagnose", "research"]
```

A share has `source` and either `links` or `into` and `items`, never both. Each item is one
name with no `/`.

`items = "*"` links every entry in `source` but dotfiles, read each time a command runs, so
a skill added to `source` is linked by the next `kennel doctor --fix` with no config edit.
`exclude = ["grill-me"]` beside it leaves those entries out; `exclude` without `"*"` is an
error. A `"*"` share claims every name in its `into`, so another share may link a name there
only when the `"*"` share excludes it, and two `"*"` shares never share an `into`. When
`source` is missing or not a folder, `doctor` reports it once and nothing in `into`
counts as an orphan. One link path belongs to one share: `kennel` refuses a config where two
shares link the same path, one share lists a path twice, or a share links a path inside
another link (a file link under a folder share's item, or under another file share's link).

| Command | Does |
| --- | --- |
| `kennel doctor` | prints every share link as ok, missing, wrong, blocked, no source or orphan; changes nothing |
| `kennel doctor --fix` | creates each missing link and any parent directory; a link that needs a hand fix stays a FAIL |
| `kennel share undo` | removes only symlinks that point at a configured share's source, orphans included |
| `kennel share prune` | removes orphans only |

Each command takes an optional share name, and after it an item, to act on less than every
share: `kennel share undo skills` removes only the `skills` share's links, and
`kennel share undo skills grill-me` only that one link. The item is a folder share's item
name, an orphan's name in its `into`, or a file share's link path (a relative path is read
from the current directory). An unknown share or item
exits 1 and changes nothing.

`kennel share add skills grill-me research` adds each item to the share's `items` and links
it; `kennel share rm skills grill-me` removes its link, only if it points into the share's
`source`, and drops it from `items`. A real file or a link elsewhere at that path is
reported, left alone, and makes `rm` exit 1. A file share takes link paths after `--link`:
`kennel share add instructions --link ~/.gemini/AGENTS.md`. Both edit `config.toml` line by
line, so every comment and key outside the edited array stays as written, and log each
config edit and link to kennel's change log. `add` refuses an item missing from `source`;
`rm` refuses to empty a share (run `share undo` and delete the table by hand). On a `"*"` share,
`rm` adds the entry to `exclude` (writing an `exclude` line under `items` when there is none)
and removes its link, and `add` takes it back out of `exclude` and links it.

An orphan is a symlink in a folder share's `into` that points inside its `source` under a
name no share lists, as when an item is dropped from `items` after `apply`, or, with
`items = "*"`, when an entry is excluded or deleted from `source`. A file share's link is
an orphan once its path leaves every share's `links` while it still points where kennel
linked it. `plan` and `doctor` report each one, `doctor` as a FAIL.

kennel finds a file share's orphans in `~/.local/state/kennel/links`, its record of every
share link it made: one line per link, the path and its target separated by a tab. `apply`
and `add` record each link in place, a link made before the record existed included, and
`undo`, `rm` and `prune` drop the lines of the links they remove. A recorded link no share
lists belongs to no share, so only the unscoped `kennel share prune` and `kennel share undo`
remove it. A recorded path that is gone or now points elsewhere is left alone, and `prune`
drops its line.

`doctor --fix` never moves or deletes a file: a real file or directory where a
link goes is reported as blocked and left alone. Profile homes need nothing extra, since
`~/.codex-work/AGENTS.md` links to `~/.codex/AGENTS.md`, which follows the share.

## Doctor

`kennel doctor` checks this machine against the config and changes nothing: the config, each
profile home's shared links, each share link, the files kennel writes into each harness (its
setup), the vault, each Claude plugin, each `[builds]` file, the synced permission rules, the routes and this shell's variables. It exits 1 on any problem and names
the fix; `--json` prints the same report for scripts.

`kennel doctor --fix` first makes every safe create the checks ask for: each profile home and
its shared links, each share link (recorded in the links record), each setup file below,
written only when its bytes change, each `[builds]` file (see [Builds](#builds)), and, with a
`[vault] home`, the permission rules (see [Permissions](#permissions)). It never moves or deletes a file; what it cannot fix
stays a `FAIL` in the report it prints after. Its writes go to stderr and the report to
stdout. Run it on every machine after installing or upgrading kennel or editing the config.

The setup files:

- **Claude's hooks.** In `<claude base>/settings.json`, a `PostToolUse` group on
  `Edit|Write|MultiEdit` runs `kennel hook vault`, and, when `[vault] home` is set, a
  `SessionStart` group runs `kennel vault sync`, and, when a context has text (see
  [Contexts](#contexts)), `kennel hook context`. kennel owns every handler whose command runs
  `kennel hook vault`, `kennel vault sync` or `kennel hook context` (or the older `vault
  hook` and `context hook`), under any path to the binary, and replaces them with its own;
  every other key, event and group keeps its place.
- **Codex's and pi's hooks**, as the `[hooks]` table below opts in. kennel's own handlers
  go to both: the edit hook as an adapter, the sync and the context hook as portable. The
  context hook goes to both even with `[hooks]` off, alone, whenever a context has text:
  Codex's file needs a `[tools.codex]` block, pi's a pi home on this machine.
- **The kennel skill.** `skills/kennel/SKILL.md` in the global skills folder of each harness
  whose home exists on this machine: how routes, the vault, sync and setup work. The text
  ships inside the binary, so it always matches this version's commands. Setup leaves a
  `skills/kennel` that is a link alone and reports it.

`kennel doctor`'s Setup section reports each of these files as current or out of date.

An optional `[hooks]` table runs Claude Code's hook scripts under Codex and pi too. With
neither key set, the Codex and pi hook files carry only the context hook, and none is written
when no context has text.

```toml
[hooks]
codex = true    # entries in <codex base>/hooks.json
pi    = true    # <pi base>/extensions/kennel-hooks.ts
```

Without a `[tools.pi]` block the pi extension goes in `$PI_CODING_AGENT_DIR` when the shell
sets it, else `~/.pi/agent`. A profile home that holds its own `settings.json`, `hooks.json` or
`extensions` folder gets its own generated files, built from the handlers in its own
`settings.json` (the base's when it has none); the pi extension asks kennel for the handlers of
that Claude home. A home that links the base entry sees the base's file.

A script in `<claude base>/hooks/` leaves Claude only when one of its first 20 lines is a
tag; a script with none is claude-only:

| Tag | Means |
| --- | --- |
| `# kennel-hook: portable` | runs unchanged on Codex's and pi's payloads |
| `# kennel-hook: adapter` | an edit guard that reads only `tool_input.file_path`; under Codex each file of an `apply_patch` is checked as its own call |

| Command | Does |
| --- | --- |
| `kennel hook list` | every Claude hook kennel reads, its tag, and whether it reaches Codex and pi |
| `kennel hook list codex\|pi` | that tool's hooks as JSON; the pi extension reads this when pi starts |
| `kennel hook codex\|pi -- <cmd>` | runs one hook on that tool's payload; every generated entry calls it |

Every `kennel hook` command but `hook list` is called by a hook file, never typed.

### Plugins

A skill folder in `<claude base>/skills/` holding `.claude-plugin/plugin.json` is a Claude Code
plugin: Claude loads it as `<name>@skills-dir`, with the hooks in its `hooks/hooks.json` and
in plugin.json's `hooks` field. The vault keeps and links it as a skill, so it syncs like any
other, and `vault ls` marks it `(plugin)`. Its hooks join Claude's hook list after
settings.json's: `hook list` names each by its plugin, and a tagged script in the plugin goes
to Codex and pi like one in `<claude base>/hooks/`. The script is found under any spelling of
the root: `${CLAUDE_PLUGIN_ROOT}/`, `"${CLAUDE_PLUGIN_ROOT}"/` or `$CLAUDE_PLUGIN_ROOT/`. Codex
and pi set neither `CLAUDE_PLUGIN_ROOT` nor `CLAUDE_PLUGIN_DATA`, so the generated command
exports both before it runs the hook: the plugin's folder, and
`<claude base>/plugins/data/<name>-skills-dir`. A plugin's commands, agents, `.mcp.json` and
`bin/` reach only Claude.

`kennel doctor`'s Plugins section runs `claude plugin validate` on each plugin in every Claude
home's skills folder, in a throwaway `CLAUDE_CONFIG_DIR` since `claude` writes `.claude.json`
into the home it starts in, and reads that home's `settings.json`: a `skills-dir` plugin runs
unless its `enabledPlugins` entry is `false`. Without `claude` on `PATH` it skips the validation
and says so.

In Codex's `hooks.json`, `doctor --fix` replaces only handlers whose command points into Claude's
hooks directory, runs kennel's own vault commands, or is a `kennel hook codex` wrapper it
generated; every other tool's group stays where it was, and generated groups follow
in `settings.json` order, then each plugin's. Codex runs an entry only while `config.toml`'s
`[hooks.state."<home>/hooks.json:<event>:<group>:<handler>"]` holds its hash, so in the same
step `doctor --fix` has `codex app-server` trust every entry kennel wrote, in the base and in
each profile home, at the hash Codex computes. Another tool's entry
keeps the trust it had: when kennel's write moves it, its trust moves with it only if Codex read
it as trusted before. Keys for positions that no longer exist are dropped. `kennel doctor`
fails on any kennel entry Codex would skip, and says so when `codex` is not on `PATH`.

`kennel hook` sets `CLAUDE_PROJECT_DIR` to the payload's `cwd`, `CLAUDE_HOME` to the Claude
home kennel routes that directory to, `KENNEL_HARNESS` to `codex` or `pi` and `KENNEL_BIN` to
kennel's own path. Under Codex it turns an `ask`, which Codex treats as a
failed hook that lets the call run, into a `deny` with the same reason, and a rewrite
(`updatedInput`), which Codex honours only beside `allow`, into a `deny` naming the
rewritten command. Under pi, `ask` opens a confirm dialog, `deny` blocks the call and a
rewrite changes the call's input.

## Contexts

A context is the runtime environment an agent session starts in: a terminal host,
multiplexer or wrapper, such as Rex, Wheel or Wheelhouse. Each one has a `detect` shell
command, which exits 0 inside it, and the text kennel injects into every Claude, Codex and
pi session that starts there. Every context that matches injects its own text, in name order.

```toml
[contexts.rex]                       # built in; a table replaces only the keys it sets
detect = '[ "$TERM_PROGRAM" = rex ] || [ -n "$REX_BLOCK" ]'
file   = "contexts/rex.md"           # or text = "..."; a relative file is read from beside config.toml

[contexts.tmux]
detect = '[ -n "$TMUX" ]'
text   = "You run inside tmux; open new panes with tmux split-window."
```

Two contexts are built in. `rex` matches a Rex pane and injects how to change a pane in place,
and how to record and restore its place when it must be closed. `wheel` matches a Wheel pane
(`WHEEL_PANE`) or a Wheelhouse agent (`WH_RUN`) and has no text until you give it one.
`text = ""` turns a context off; a context with no text never runs its detection. `detect`
runs through `/bin/sh -c` with stdin closed and output discarded; every detection runs at
once, and one still running after 2 seconds is killed and counts as no match.

`kennel hook context` is the `SessionStart` hook `doctor --fix` writes: it prints Claude's
`hookSpecificOutput.additionalContext` JSON when anything matches and nothing otherwise, and
always exits 0, sending a broken config or a slow detection to stderr. Codex reads the same
JSON from its `SessionStart` hook. pi has no event that adds context at session start: its
extension collects the text in `session_start` and sets it as the `kennel-context` system
prompt section in `before_agent_start`, so the model has it from the first turn.

| Command | Does |
| --- | --- |
| `kennel context` | each context, whether this shell is inside it, where its text comes from, and its detect |
| `kennel context rex-place [block] [--json]` | a Rex pane's session, window, neighbour, side, ratio and label, and the `rex run` command that recreates it there; with no block, `$REX_BLOCK` |

## Vault

The vault keeps skills, snippets, hook scripts, status line scripts, recipes and the synced permission rules (see [Permissions](#permissions)), with every change committed. It lives in
`~/.local/share/kennel/` (`$XDG_DATA_HOME/kennel/` when set): the files in `vault/`
(`skills/<name>/`, `snippets/<name>.md`, `hooks/<name>`, `statuslines/<name>`, `recipes/<name>.md`, `permissions/<name>.json`) and their history in `vault.git/`
beside it, so the folder holds no `.git`.

With a home set, every machine's vault syncs with one git repository, such as a bare
repository on an always-on machine:

```toml
[vault]
home = "box:.local/share/kennel/home.git"     # any git URL; no key = the vault never syncs
```

`kennel vault sync` commits local changes, merges home's `main` and pushes. Every other vault
command syncs first, and an edit committed by the edit hook starts a sync in the background,
so an agent's edit never waits on the network. A vault created on a machine whose config names
a home starts from home's history. When home is unreachable the local commits stay and the
next sync sends them; `vault sync` itself exits 1, other commands carry on. When two machines
changed the same lines of a file, home's version stays in place and this machine's goes to
`vault/.conflicts/<host>/<path>` (`.1`, `.2` … for later ones), which is never committed; a
file deleted on one side and edited on the other keeps the edit. A permission file changed on
both sides merges its rules instead. A vault that already had
files before its home was set shares no history with home, and sync refuses it, unless those
files are all permission files.

Items sync one at a time: the vault holds every machine's items, and a machine uses one only
once `vault install` links it; the permission rules need no install. An entry in a harness folder that is not a link into the vault,
such as a per-machine variant of a skill, is never touched by join, sync or install. When home
removes an item a link on this machine points at, the sync that removes it prints the link and
its two fixes: `kennel vault unlink <path>` keeps a copy of the item as it was, removing the link
drops it. `kennel doctor` keeps listing the link until one of them is done.

| Command | Does |
| --- | --- |
| `kennel vault join <home>` | writes `[vault] home` into config.toml (creating it when missing) and starts the vault from home's history; links nothing. Refuses a vault with its own history and a config that names another home, and writes no config when home is unreachable. A local path is written absolute, from `~` |
| `kennel vault add <path> [--kind statusline\|hook\|recipe]` | copies a skill folder or snippet `.md` into the vault, or with `--kind` one script into `statuslines/` or `hooks/` or one recipe into `recipes/`, commits it, moves the original to `~/.Trash` and puts a link to the vault copy where it was |
| `kennel vault install <item> <claude\|codex\|pi> [--profile <name>]... \| --tool \| --project <dir>] [--event <Event> [--matcher <pattern>]]` | links a vault skill into that harness's skills folder in the `personal` profile (`--profile` names others, `--tool` every profile; recorded in `[installed]`), or the one at the project's git root with `--project`; `--event` (Claude hooks) also registers the hook in each target's `settings.json`, touching only the entry for that script. Links a vault skill into that harness's global skills folder, or the one at the project's git root (`.claude/skills`, `.agents/skills`, `.pi/skills`); links a vault hook into Claude's `hooks/`, or the project's `.claude/hooks` (each machine's `settings.json` picks which hooks run). An original already at the link's path goes to `~/.Trash` when its files equal the item's last commit; otherwise install refuses, naming each differing file. Links a vault status line into Claude's home and sets `statusLine` in its `settings.json` to run it, refusing when `statusLine` already runs another command |
| `kennel vault rm <item>` | moves the item to `~/.Trash` and commits its removal, and deletes the venv kennel built for a removed skill; refuses while a link points at it, listing each link, and refuses a snippet a recipe includes and a recipe `[builds]` names |
| `kennel vault copy <item> <path>` | writes the item's files to `<path>` (inside it when it is a folder) and records `"<path>" = "vault:<item>@<sha>"` in config.toml's `[copied]` table, changing no other line |
| `kennel vault update <path>` | rewrites a recorded copy to the item's last commit and its `[copied]` sha; refuses a copy whose files differ from the commit it records |
| `kennel vault unlink <path>` | replaces a link to a vault item with the item's files at its last commit and records it in `[copied]`, so it updates like a copy; a link to an item home removed gets the files from before the removal |
| `kennel vault ls [--json]` | the vault's skills, snippets, hooks, status lines and recipes (a skill that is a Claude plugin marked `(plugin)`), each with the links to it on this machine: path, the harnesses that read that folder, and the project for a project link (`not linked` when none); and each `[copied]` copy with the item's last commit; a copy the vault moved ahead of names its `update` command; a skill with `requirements.txt` shows its venv folder and state; a recipe shows the files it builds on this machine (`builds nothing on this machine` when none) |
| `kennel vault venv <skill>` | the skill's venv folder and its state: `current`, `missing`, `stale` (`requirements.txt` changed since the build), `failed` (the last build from this `requirements.txt` failed) or `unmanaged` (a folder kennel did not build is there) |
| `kennel vault venv --build` | builds every venv a linked skill needs that is not current, retrying a failed one, and removes the venvs of skills the vault no longer holds; uv's last line names a failure. Neither `venv` command syncs first |
| `kennel vault sync` | merges with `[vault] home` and pushes; prints each conflict copy |
| `kennel vault log <item>` | the item's commits: short sha, time, message |
| `kennel vault show <item>[@<rev>]` | the item at a commit: a file's text, or each file of a skill under a `==> path <==` header |
| `kennel vault commit --session <id> --harness <h> <file>` | commits one file an agent edited, naming the harness and session |
| `kennel hook vault` | the edit hook: reads a PostToolUse payload on stdin and runs `vault commit` on its `tool_input.file_path` when that resolves inside the vault, naming the payload's `session_id` and the harness; any other file returns at once, and no vault is created |

An item is a path inside the vault (`skills/recomp`, `skills/recomp/SKILL.md`) or a bare
name (`recomp`). Every vault command first commits any change made outside kennel as one
`sweep` commit. `vault add` is the one kennel command that moves a file of yours; it
refuses a link, a name the vault already holds and a folder that is its own git repository.
`install` never replaces what is already at the link's path. `rm` finds links in each
harness's skills folders in the base and profile homes, and every link `add` and `install`
made, recorded in `~/.local/state/kennel/vault-links`. A copy is plain files a project
commits; `update` replaces them only when they match the recorded commit, so it never
loses an edit.

A skill that needs Python packages lists them in `requirements.txt` at its top. kennel builds
a venv from it with [uv](https://docs.astral.sh/uv/) at `~/.local/share/kennel/venvs/<skill>/`,
outside the vault, on every machine that links the skill, so the skill runs
`~/.local/share/kennel/venvs/<skill>/bin/python`. `vault install` builds it before it exits;
a sync that brings a changed `requirements.txt` starts the rebuild in the background and
prints which skills it rebuilds. A rebuild happens beside the old venv and replaces it only
once every package installed, so a failed one leaves the old venv working; a failed build is
not retried in the background until `requirements.txt` changes. kennel deletes and rebuilds
only the venvs it built, which carry a `.kennel-requirements` stamp, and leaves any other
folder at that path alone; `vault ls` and `kennel doctor` show each venv's state.

### Builds

A build is a real file, such as `~/.claude/CLAUDE.md`, that kennel writes from a vault recipe.
A recipe (`recipes/<name>.md`, filed with `kennel vault add <file> --kind recipe`) is text
lines copied as written and `@snippets/<name>.md` lines, each replaced by that snippet; any
other `@` line, such as a Claude Code `@path` import, is text. Each machine names its own
builds in config.toml:

```toml
[builds]
"~/.claude/CLAUDE.md" = "recipes/agent.md"
```

`kennel build` writes each one. The built file holds the recipe's text and the snippets and
nothing else, so it reads as an authored file. Edit the snippet or the recipe in the vault, not
the built file: kennel keeps the hash of each file it wrote in `~/.local/state/kennel/built.json`,
and `kennel build` moves a file at that path that was edited by hand, or written by something
else, to the Trash before it writes the build. A sync, a vault command and `doctor --fix` leave
such a file and report it. A link at that path is refused. After every vault command and sync,
kennel rebuilds each build whose recipe or snippets changed; `kennel doctor`'s Builds section
shows each one's state. `vault rm` refuses a snippet any recipe includes and a recipe
`[builds]` names.

An entry can be a table, `"~/.claude/CLAUDE.md" = { recipe = "recipes/agent.md", marks = true }`.
`marks = true` puts a `<!-- kennel: <source> -->` line above each part; it is off by default.
Claude Code removes those lines before the model sees the file. Codex and pi do not: in an
`AGENTS.md`, every marker is sent to the model in every session.

The edit hook is `kennel hook vault`, which `kennel doctor --fix` wires into Claude, Codex
(matching `apply_patch` too, one call per file) and pi. `kennel hook` sets `KENNEL_HARNESS`
to `codex` or `pi`, which the commit message names beside the session id; under Claude it
is `claude`.

### Permissions

With a `[vault] home`, the permission rules of Claude and Codex travel between machines. The
vault holds one file per harness:

```json
{
  "allow": ["Edit(~/work/**)", "Monitor"],
  "ask": [],
  "deny": []
}
```

That is `permissions/claude.json`: the `allow`, `ask` and `deny` lists of Claude's
`settings.json` in its base home. `permissions/codex.json` holds Codex's `approval_policy` and
`sandbox_mode` from `config.toml` and the rules in `rules/default.rules`, the file Codex adds
to when you approve a command for good, each as one `prefix_rule(...)` line. Every other key
(hooks, env, `defaultMode`, `additionalDirectories`) and every other `.rules` file stays on its
machine.

A profile whose home holds its own `settings.json`, `config.toml` or `rules` folder syncs it with
the same profile on other machines, through a file of its own such as
`permissions/claude-work.json`; its rules never mix with the base home's. A profile home that
links the base's file uses the base's rules.

After every vault sync and in `kennel doctor --fix`, kennel merges each home's rules with
the vault's. It keeps the set this machine last synced in
`~/.local/share/kennel/permissions-synced.json`, so a rule added here goes into the vault, a
rule removed here leaves it, and every other change comes from the vault. A machine that has
never synced adds its rules to the vault's and takes the vault's settings, and a file that is
missing takes the vault's rules and removes none. When two machines change their rules at the
same time, the next sync keeps both changes.

The vault holds a rule's path under the home from `~` (`Edit(//home/me/work/**)` is
`Edit(~/work/**)`), which Claude reads on every machine. A rule that names any other absolute
path, such as `Read(//srv/data/**)` or `Bash(/home/me/bin/x:*)`, stays on its machine, as do
Codex's `network_rule` and `host_executable` calls and an `approval_policy` written as a table.
A file keeps its own order, spelling and comments: kennel only takes out rules and adds rules
at the end. `kennel doctor`'s Permissions section says which side is behind.

## Reading what a harness gets

| Command | Does |
| --- | --- |
| `kennel harness show <skills\|guidance\|permissions\|hooks\|mcp\|statusline> [--scope global\|<dir>] [--harness claude\|codex\|pi] [--json]` | lists one section for one harness: a Project block for the folder's git root, then a Global block from the home its route picks. `mcp` replaces secret-looking values in server commands, args and URLs (secret-named flags and variables, auth headers, URL user info, query values) with `REDACTED`; env and headers are left out. `statusline` shows Claude's `statusLine` command, the script it runs and the vault item behind it, and `unsupported` with the reason for Codex and pi |
| `kennel vault file log <path> [--json]` | the commits that touched the file, from the vault's history when the file is in the vault, else from its git repository; `[]` when no repository tracks it or the repository has no commits |
| `kennel vault file show <path>[@<rev>]` | the file's text at a commit |

`--scope global` reads each harness's base home with no profile. Codex hooks that run one of
Claude's hook scripts are marked as generated from Claude's hooks.

| Command | Does |
| --- | --- |
| `kennel harness recent [--json]` | the folders Claude sessions ran in, newest first, from every profile's Claude `projects` folder; worktrees, temp folders and `~/Library` are left out |
| `kennel mcp` | the harness app as a stdio MCP server |

### The harness app

`kennel mcp` serves one MCP App, `ui://kennel/harness`, and a `harness` tool that opens it.
The tool takes an optional `directory` (left out: the Global scope) and `harness` (`claude`,
`codex` or `pi`; left out: Claude). The app shows one scope and one harness at a time: a
file tree, the selected file's text and its commits. It reads everything by running kennel
commands through the server's app-only `kennel` tool, which runs only `harness show`,
`harness recent`, `file log`, `file show` and `vault ls`, `add`, `install`, `unlink`, `copy`,
`update` and `rm`. It acts only on what it ran a listing for: `file log` and `file show` read
files a `harness show` or `vault ls` listed; `vault add`, `unlink` and `update` take a skill
folder a Skills page listed; `vault copy` writes into a skills folder one listed; `vault
install --project` names a project the app opened.

The Vault group lists Skills and Snippets. On a vault skill, **Add** links it into the
harness's skills for the scope shown, **Copy** (in a project) writes a recorded copy, and
**Remove** runs `vault rm` after asking. **Save a skill…** moves a skill from the Skills page
into the vault, after asking. On the Skills page a vault-linked skill shows the vault icon
and **Unlink and copy**; a copy whose vault item has a newer commit shows **Update**.

To add it to Claude Desktop, put this in
`~/Library/Application Support/Claude/claude_desktop_config.json` and restart Claude Desktop:

```json
{
  "mcpServers": {
    "kennel": { "command": "/Users/you/go/bin/kennel", "args": ["mcp"] }
  }
}
```

## Routes

`~/.config/kennel/routes`, one `<path> <profile>[:tool,tool] [expiry]` per line:

- The longest matching path wins, tool by tool. A row naming tools (`work:codex`) routes
  only those; a row naming none routes every tool.
- A directory holds one assignment per tool. Assigning on it replaces what it says for the
  tools named, and an assignment naming no tool replaces everything on that directory, so
  nothing stacks and a timed assignment leaves the directory unrouted when it ends.
- Inside a git repo or linked worktree, kennel matches the main repo's path rather than
  the current directory, so a worktree anywhere on disk follows its repo's route.
- The expiry is a UTC time (`2026-11-21T19:30:00Z`), which kennel writes, or a last day
  (`2026-11-21`), which lasts through that day. A row past it is deleted on the next `cd`.
- A row naming a profile the config lacks is ignored, and `kennel route --all` and `doctor`
  flag it; so is a tool the config lacks.

```sh
kennel route work                       # this repo (or folder), every tool, for good
kennel route work 3h                    # for three hours
kennel route personal codex 3h          # only Codex, for three hours; Claude keeps its route
kennel route work 2026-12-05            # through the end of that day
kennel route work wed                   # through the end of the coming Wednesday
kennel route work /                     # every folder with no route of its own
kennel route work ~/Work                # a path; it starts with /, ~ or .
kennel route work ~/Projects/client-x claude 1w
kennel route --clear ~/Projects/client-x
kennel route                            # what this folder gets, and the rows that give it
kennel route --all                      # every assignment, one line per tool
```

`kennel route <profile> [<path>] [tool...] [<end>]` assigns, and prints one line per tool,
whether the routes file holds the change as one row or several. The profile is the first word.
A path starts with `/`, `~` or `.`. The end is a bare last word; with none the assignment
lasts until cleared.

`kennel route --clear [<path>]` removes every assignment on that one directory (this repo's
root when no path is given), never a parent's or a child's. On a directory with no
assignment of its own it removes nothing, exits 1, and names the parent that gives the
profile and the `kennel route --clear <parent>` line that removes it.

A row on `/` matches every folder, so any longer route still wins; `kennel route --clear /`
removes it.

The end takes a duration, units `y m w d h m s` largest first with any left out (`1d`,
`3h30m`, `1w2d`, `1y6m`, `90s`), or a last day: a date, `2026-08-15`, or a weekday, `wed`
(three letters or more), which is today or the next one after. An `m` is months when
a `w`, `d`, `h` or `m` follows it or it ends the duration right after a `y`; otherwise
minutes, so a lone `5m` is five minutes. Expired rows are deleted on the next `cd`.

## Compatibility

`kennel harness compat` prints what kennel does with each syncable element (skills, plugins, snippets, hook
scripts, status lines, guidance, permissions, MCP servers, the kennel skill) in Claude, Codex
and pi: `links`, `generates`, `syncs`, `reads only` or `unsupported`, each with its reason;
`kennel harness compat --json` prints the same table as JSON. The table follows how each harness
works, so no config changes it. A command asked to do what a cell does not allow, such as
`vault install` of a snippet, exits 1 naming the cell and its reason.

## Checking it

| Command | Prints |
| --- | --- |
| `kennel route` | the profile this directory gets (each tool's, when they differ), each tool's home, and the rows that give them |
| `kennel profile` | each profile and the folder it uses for each tool; `profile add`, `set` and `rm` edit `config.toml` |
| `kennel status` | this directory's route, whether the vault is in sync with its home, and how many problems `doctor` finds |
| `kennel doctor [--fix] [--json]` | config, every shared symlink, every share link, whether kennel's hook files are current, the vault (home and commits ahead and behind, each conflict copy and each link to a removed item, with its fix; read without the network or a sync), each Claude plugin (`claude plugin validate` and its `enabledPlugins` entry), ignored routes, and whether this shell's variables match the route for `$PWD`; exits 1 on any problem |

Every change kennel makes on disk (route edits, expiry drops, homes and links it
creates) is logged with a timestamp to `~/.local/state/kennel/kennel.log`. The share links
it made are also kept, one per line, in `~/.local/state/kennel/links`; `kennel env` reads
neither file.

## What each tool keeps per account

**Claude Code.** The login is a keychain entry named from the hash of `CLAUDE_CONFIG_DIR`,
so one profile's token does not work in another. The account file `.claude.json` (account,
user and machine ids, onboarding state) sits inside each profile home, except for the
default home, whose copy is `~/.claude.json`, beside it. Keep `.claude.json`,
`settings.local.json` and usage caches out of `shared`. The `env` block in `settings.json`
reaches only Claude's child processes, never Claude itself, which is why the variable has
to come from the shell.

**Codex.** The login is `auth.json` inside `CODEX_HOME`. An empty home reports
`Not logged in` from `codex login status`. The sqlite databases (`state_*`, `logs_*`,
`thread_history_*`, `memories_*`), `sessions/`, `history.jsonl`, `installation_id` and
`.codex-global-state.json` belong to one install and stay unshared. Codex's own
`--profile` flag is unrelated: it picks a settings overlay inside one home and never
changes `CODEX_HOME`.

**Pi.** The login is `auth.json` (API keys and OAuth credentials) inside
`PI_CODING_AGENT_DIR`. `sessions/` and `trust.json` (the projects trusted to load their
`.pi` config) belong to one account, and `models-store.json` and `crashes.json` are caches;
keep them all out of `shared`. `settings.json`, `keybindings.json`, `models.json`,
`mcp.json`, `AGENTS.md`, `SYSTEM.md`, `APPEND_SYSTEM.md`, `extensions/`, `skills/`,
`prompts/` and `themes/` are user configuration and can be shared; `npm/` and `git/` hold
the Pi packages `settings.json` declares, so share them with it, and `bin/` holds the `fd`
and `rg` Pi downloads. `install/` holds Pi's own releases, which the `pi` launcher finds from
its own path, never from `PI_CODING_AGENT_DIR`; leave it in `~/.pi/agent`, unshared.

Log a new profile in once with its variable set, for example
`CODEX_HOME=~/.codex-work codex login`.
