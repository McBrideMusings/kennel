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
launches, gets the right home. bash has no directory-change hook, so `kennel init bash` wraps
`cd`, `pushd` and `popd` (leaving alone any you already define as functions) and checks
`$PWD` from `PROMPT_COMMAND` for every other way of changing directory.

## Install

```sh
go install github.com/McBrideMusings/kennel@latest   # or `go install .` in a checkout
echo 'command -v kennel >/dev/null && eval "$(kennel init zsh)"' >> ~/.zshrc
# bash: echo 'command -v kennel >/dev/null && eval "$(kennel init bash)"' >> ~/.bashrc
# fish: echo 'command -q kennel; and kennel init fish | source' >> ~/.config/fish/config.fish
```

## Config

`~/.config/kennel/config.toml` (`KENNEL_CONFIG_DIR` moves the directory):

```toml
[tools.claude]
# env = "CLAUDE_CONFIG_DIR"   built in for claude, codex and pi; set it to override
base   = "~/.claude"
shared = ["skills", "CLAUDE.md", "settings.json"]

[tools.codex]
base   = "~/.codex"
shared = ["skills", "AGENTS.md", "config.toml"]

[profiles.personal]           # no homes: every tool uses its default

[profiles.work]
claude = "~/.claude-work"
codex  = { home = "~/.codex-work", shared = ["skills"] }
```

- `base` and `shared` are required for every tool. `env` is required only for a tool
  kennel has no built-in variable for.
- A tool left out of a profile gets its variable unset, so it runs on its default home.
- `shared` names items inside `base`. `kennel doctor --fix` creates each profile home and
  symlinks every shared item in it back to the base, so skills, instructions and settings
  are edited once. Everything not shared stays per profile: the login and the account's
  own state.
- A profile's tool is a home path, which links the tool's `shared` items, or a table with
  `home` and its own `shared`, which replaces the tool's list for that home: above,
  `~/.codex-work` links only `skills` and keeps its own `AGENTS.md`. When an item leaves the
  list a home uses, `kennel doctor` reports its link to the base as
  unshared and exit 1; kennel never removes it, so delete it by hand to give the profile
  its own copy.

## Profile variables

An optional `[env.<profile>]` table gives a folder routed to that profile environment variables read from one
dotenv file, for example the account keys a profile's tools use:

```toml
[env.work]
file = "~/.claude-work/.env"
vars = ["CLOUDFLARE_API_TOKEN", "CLOUDFLARE_ACCOUNT_ID"]
```

- Only the names in `vars` are exported; the rest of the file stays out of the shell. A name the file lacks is left
  unset, and `kennel which` prints `name (missing from <file>)`. It never prints a value.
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
setup), the vault, each Claude plugin, each `[builds]` file, the routes and this shell's variables. It exits 1 on any problem and names
the fix; `--json` prints the same report for scripts.

`kennel doctor --fix` first makes every safe create the checks ask for: each profile home and
its shared links, each share link (recorded in the links record), each setup file below,
written only when its bytes change, and each `[builds]` file (see [Builds](#builds)). It never moves or deletes anything; what it cannot fix
stays a `FAIL` in the report it prints after. Its writes go to stderr and the report to
stdout. Run it on every machine after installing or upgrading kennel or editing the config.

The older `kennel link`, `kennel setup plan|apply` and `kennel share plan|apply` still run
and print the command that replaces them.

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
sets it, else `~/.pi/agent`. A profile home sees the generated file only when the base entry
holding it, `hooks.json` for Codex or `extensions` for pi, is in the shared list that home
uses; `doctor --fix` names each profile home that misses it, and exits 1 for a file `[hooks]`
opts into (a home that misses only the context hook is a warning).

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
each profile home that shares `hooks.json`, at the hash Codex computes. Another tool's entry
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

The vault keeps skills, snippets, hook scripts, status line scripts and recipes, with every change committed. It lives in
`~/.local/share/kennel/` (`$XDG_DATA_HOME/kennel/` when set): the files in `vault/`
(`skills/<name>/`, `snippets/<name>.md`, `hooks/<name>`, `statuslines/<name>`, `recipes/<name>.md`) and their history in `vault.git/`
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
file deleted on one side and edited on the other keeps the edit. A vault that already had
files before its home was set shares no history with home, and sync refuses it.

Items sync one at a time: the vault holds every machine's items, and a machine uses one only
once `vault install` links it. An entry in a harness folder that is not a link into the vault,
such as a per-machine variant of a skill, is never touched by join, sync or install. When home
removes an item a link on this machine points at, the sync that removes it prints the link and
its two fixes: `kennel vault unlink <path>` keeps a copy of the item as it was, removing the link
drops it. `vault status` and `kennel doctor` keep listing the link until one of them is done.

| Command | Does |
| --- | --- |
| `kennel vault join <home>` | writes `[vault] home` into config.toml (creating it when missing) and starts the vault from home's history; links nothing. Refuses a vault with its own history and a config that names another home, and writes no config when home is unreachable. A local path is written absolute, from `~` |
| `kennel vault add <path> [--kind statusline\|hook\|recipe]` | copies a skill folder or snippet `.md` into the vault, or with `--kind` one script into `statuslines/` or `hooks/` or one recipe into `recipes/`, commits it, moves the original to `~/.Trash` and puts a link to the vault copy where it was |
| `kennel vault install <item> <claude\|codex\|pi> [--project <dir>]` | links a vault skill into that harness's global skills folder, or the one at the project's git root (`.claude/skills`, `.agents/skills`, `.pi/skills`); links a vault hook into Claude's `hooks/`, or the project's `.claude/hooks` (each machine's `settings.json` picks which hooks run). An original already at the link's path goes to `~/.Trash` when its files equal the item's last commit; otherwise install refuses, naming each differing file. Links a vault status line into Claude's home and sets `statusLine` in its `settings.json` to run it, refusing when `statusLine` already runs another command |
| `kennel vault rm <item>` | moves the item to `~/.Trash` and commits its removal, and deletes the venv kennel built for a removed skill; refuses while a link points at it, listing each link, and refuses a snippet a recipe includes and a recipe `[builds]` names |
| `kennel vault copy <item> <path>` | writes the item's files to `<path>` (inside it when it is a folder) and records `"<path>" = "vault:<item>@<sha>"` in config.toml's `[copied]` table, changing no other line |
| `kennel vault update <path>` | rewrites a recorded copy to the item's last commit and its `[copied]` sha; refuses a copy whose files differ from the commit it records |
| `kennel vault unlink <path>` | replaces a link to a vault item with the item's files at its last commit and records it in `[copied]`, so it updates like a copy; a link to an item home removed gets the files from before the removal |
| `kennel vault ls [--json]` | the vault's skills, snippets, hooks, status lines and recipes (a skill that is a Claude plugin marked `(plugin)`), each with the links to it on this machine: path, the harnesses that read that folder, and the project for a project link (`not linked` when none); and each `[copied]` copy with the item's last commit; a copy the vault moved ahead of names its `update` command; a skill with `requirements.txt` shows its venv folder and state; a recipe shows the files it builds on this machine (`builds nothing on this machine` when none) |
| `kennel vault venv <skill>` | the skill's venv folder and its state: `current`, `missing`, `stale` (`requirements.txt` changed since the build), `failed` (the last build from this `requirements.txt` failed) or `unmanaged` (a folder kennel did not build is there) |
| `kennel vault venv --build` | builds every venv a linked skill needs that is not current, retrying a failed one, and removes the venvs of skills the vault no longer holds; uv's last line names a failure. Neither `venv` command syncs first |
| `kennel vault sync` | merges with `[vault] home` and pushes; prints each conflict copy |
| `kennel vault status [--json]` | commits ahead of and behind home as of the last sync, each file under `.conflicts/`, and each link on this machine to an item the vault no longer holds; never reaches the network |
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

`kennel build` writes each one. The file starts with a header holding the recipe's hash and a
hash of the rest, and each part sits under a `<!-- kennel: <source> sha256:<hash> -->` line;
Claude Code strips block-level HTML comments before loading the file, so the markers cost no
context. An edit to the built file goes back to its source: `kennel build` and the edit hook
write each part whose text changed into its snippet or the recipe and commit it, and a part
left alone never overwrites the vault, so a change another machine synced stays. A source
changed both in the file and in the vault since the build stops that build with a message
naming it, and nothing is written. A file at that path kennel did not build is moved to the
Trash by `kennel build` only; a sync, a vault command and `doctor --fix` leave it and report
it. A link at that path is refused. After every vault command and sync, kennel rebuilds each
build whose recipe or snippets changed; `kennel doctor`'s Builds section shows each one's
state. `vault rm` refuses a snippet any recipe includes and a recipe `[builds]` names.

The edit hook is `kennel hook vault`, which `kennel doctor --fix` wires into Claude, Codex
(matching `apply_patch` too, one call per file) and pi. `kennel hook` sets `KENNEL_HARNESS`
to `codex` or `pi`, which the commit message names beside the session id; under Claude it
is `claude`.

## Reading what a harness gets

| Command | Does |
| --- | --- |
| `kennel harness show <skills\|guidance\|permissions\|hooks\|mcp\|statusline> [--scope global\|<dir>] [--harness claude\|codex\|pi] [--json]` | lists one section for one harness: a Project block for the folder's git root, then a Global block from the home its route picks. `mcp` replaces secret-looking values in server commands, args and URLs (secret-named flags and variables, auth headers, URL user info, query values) with `REDACTED`; env and headers are left out. `statusline` shows Claude's `statusLine` command, the script it runs and the vault item behind it, and `unsupported` with the reason for Codex and pi |
| `kennel file log <path> [--json]` | the commits that touched the file, from the vault's history when the file is in the vault, else from its git repository; `[]` when no repository tracks it or the repository has no commits |
| `kennel file show <path>[@<rev>]` | the file's text at a commit |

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
- Of rows at one path, the last wins. `kennel use` appends, so a short switch sits on top
  of the row under it, and when it expires the tools it moved fall back to that row.
- Inside a git repo or linked worktree, kennel matches the main repo's path rather than
  the current directory, so a worktree anywhere on disk follows its repo's route.
- The expiry is a UTC time (`2026-11-21T19:30:00Z`), which kennel writes, or a last day
  (`2026-11-21`), which lasts through that day. A row past it is deleted on the next `cd`.
- A row naming a profile the config lacks is ignored, and `route list` and `doctor` flag it;
  so is a tool the config lacks.

```sh
kennel use work                         # this repo (or folder), every tool, for 1d
kennel use personal codex --until 3h    # only Codex, for three hours; Claude keeps work
kennel use work --until 2026-12-05      # through the end of that day
kennel use work --until wed             # through the end of the coming Wednesday
kennel use work / --permanent           # every folder with no route of its own
kennel use work ~/Work --permanent      # a path; it starts with /, ~ or .
kennel use work ~/Projects/client-x claude --until 1w
kennel route rm ~/Projects/client-x
kennel route list
```

`use`, `route rm` and `route prune` print one line per tool, whether the routes file holds the
change as one row or several.

A row on `/` matches every folder, so any longer route still wins; `kennel route rm /`
removes it.

`--until` takes a duration, units `y m w d h m s` largest first with any left out (`1d`,
`3h30m`, `1w2d`, `1y6m`, `90s`), or a last day: a date, `2026-08-15`, or a weekday, `wed`
(three letters or more), which is today or the next one after. An `m` is months when
a `w`, `d`, `h` or `m` follows it or it ends the duration right after a `y`; otherwise
minutes, so a lone `5m` is five minutes. With neither `--until` nor `--permanent` a row lasts
`1d`, and every write prints its end time. A new row replaces an older one at its path only
when it routes every tool the older one does for at least as long.

## Compatibility

`kennel compat` prints what kennel does with each syncable element (skills, plugins, snippets, hook
scripts, status lines, guidance, permissions, MCP servers, the kennel skill) in Claude, Codex
and pi: `links`, `generates`, `reads only` or `unsupported`, each with its reason;
`kennel compat --json` prints the same table as JSON. The table follows how each harness
works, so no config changes it. A command asked to do what a cell does not allow, such as
`vault install` of a snippet, exits 1 naming the cell and its reason.

## Checking it

| Command | Prints |
| --- | --- |
| `kennel which [dir]` | the profile a directory gets (each tool's, when they differ) and each tool's home |
| `kennel homes <tool>` | each profile's home for one tool, tab-separated, for scripts |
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
