---
name: kennel
description: How kennel manages this machine's coding-agent setup — which profile a folder routes to, the vault of synced skills and hooks, and the hooks kennel writes into Claude, Codex and pi. Read before editing a skill or hook that is a link into ~/.local/share/kennel/vault, before moving or deleting anything under a harness's skills folder, and when a skill, hook or profile is missing or wrong.
---

<!-- written by kennel setup apply, which replaces this file -->

# kennel

kennel routes each folder to a coding-agent profile and keeps one vault of skills, snippets
and hook scripts that syncs between machines. `kennel help` prints every command.

## The vault

- The vault is `~/.local/share/kennel/vault`, a git work tree whose git dir is
  `~/.local/share/kennel/vault.git` (there is no `.git` inside the vault folder).
- A skill in `~/.claude/skills`, `~/.codex/skills` or `~/.pi/agent/skills` that is a
  symlink into the vault is a vault item. Edit it through the link like any file: kennel's
  edit hook commits each edit and syncs it. Never copy it out, replace the link with a
  folder, or run git in the vault yourself.
- Only items linked on purpose sync. A real folder beside the links belongs to this machine
  or to another app; kennel leaves it alone, and so should you.
- `kennel vault ls` lists the items, where this machine links each, and each recorded copy; `kennel vault log <item>` and
  `kennel vault show <item>@<rev>` read an item's history.
- A skill holding `.claude-plugin/plugin.json` is also a Claude plugin (`<name>@skills-dir`),
  its hooks in `hooks/hooks.json`; it syncs as a skill, and `kennel hook list` shows its hooks.
- `kennel vault install <item> <claude|codex|pi> [--profile <name>]... | --tool | --project <dir>] [--event <Event> [--matcher <pattern>]]` links a skill, or a hook
  into the personal profile's home by default, other profiles with `--profile`, every profile with `--tool` (recorded in `[installed]`; `doctor --fix` fills a profile added later), and with `--event` registers a hook in `settings.json`. It links a skill, or a hook into Claude's hooks folder; an original with the vault's bytes goes to the Trash, a
  different one is refused. `kennel vault add <path>` moves a skill folder or snippet into the vault, and
  `--kind statusline|hook` a status line or hook script, and links
  it back. `kennel vault rm <item>` removes an item no link points at.
- A file named in config.toml's `[builds]`, such as `~/.claude/CLAUDE.md`, is written by
  `kennel build` from a vault recipe (`recipes/<name>.md`): its text lines as written, each
  `@snippets/<name>.md` line replaced by that snippet. Edit the snippet or recipe, never the built
  file: every sync rebuilds it, and a hand-edited built file goes to the Trash first. `kennel vault add <file> --kind recipe` files a recipe.
- With a `[vault] home`, Claude's `allow`/`ask`/`deny` rules and Codex's `approval_policy`,
  `sandbox_mode` and `rules/default.rules` sync through the vault's `permissions/` files on
  every sync and `kennel doctor --fix`. Add or remove a rule in the harness's own file as
  usual; never hand-copy rules to another machine. A rule naming an absolute path stays on
  its machine; write a path under the home as `~/…` to share it. A profile with its own
  settings file syncs with the same profile elsewhere.
- A skill that needs Python packages lists them in `requirements.txt` at its top and runs
  `~/.local/share/kennel/venvs/<skill>/bin/python`; kennel builds that venv with uv on every
  machine that links the skill. `kennel vault venv <skill>` prints its folder and whether it
  is `current`; `kennel vault venv --build` builds the ones that are not.
- `kennel harness compat` says what kennel does with each kind of item in Claude, Codex and pi
  (`links`, `generates`, `syncs`, `reads only`, `unsupported`) and why. Run it before assuming a
  harness supports something; a command it does not allow exits 1 with that reason.

## Changing guidance

- The vault keeps several variants of skills, snippets and recipes on purpose, so different
  configurations of guidance can be tried and compared. It is not a set of copies to bring
  into line.
- A fix to guidance changes this machine's setup only: this machine's recipe, or a new snippet
  variant that only this machine's recipe names. Never edit a snippet another recipe also
  names (that changes other machines); in a built file, a change to a part that comes from
  such a snippet goes into a new variant instead.
- Never search the vault for other copies of a rule to fix, and never offer to edit kennel's
  skills, other vault skills or their descriptions. Edit a vault item only when the person
  names it.

## Syncing

- `[vault] home` in `~/.config/kennel/config.toml` names the one home repository every
  machine syncs with; `kennel vault join <home>` sets it on a new machine and links nothing. `kennel vault sync` merges home's commits and pushes this machine's.
  It also runs at every session start and after every vault edit.
- `kennel status` reports commits ahead of and behind home without the network and counts
  conflict copies; `kennel doctor` lists each one.
- When two machines changed the same file, home's version stays in place and this machine's
  goes to `vault/.conflicts/<host>/<path>`. Merge it by hand into the item, then delete the
  conflict copy; conflict copies are never committed. A `permissions/` file changed on both
  sides merges its rules instead.

## Routes and profiles

- `kennel route <profile> [<path>] [tool...] [<end>]` routes a path, or the current folder's
  repo, until the end (`3h`, `2026-12-24`, `wed`) or for good when none is given. A directory
  holds one assignment per tool, so a new one replaces the old. The path `/` routes every folder
  with no route of its own. `kennel route --clear [<path>]` removes the assignment on that one
  directory. `kennel route` prints the profile and homes this folder gets and the rows that give
  them; `kennel route --all` lists every assignment, one line per tool.
  `kennel profile` lists the profiles and the folder each uses for each tool; `kennel status` is
  one screen of route, vault sync and doctor's problem count. The shell hook applies a route on
  every `cd`.
- `kennel harness show <skills|guidance|permissions|hooks|mcp> [--scope global|<dir>]
  [--harness claude|codex|pi]` prints what one harness gets in a scope.

## Setup and health

- `kennel doctor` checks this machine against the config and changes nothing; `kennel doctor
  --fix` first creates what is missing: profile links, share links, kennel's hooks in
  Claude's settings.json, Codex's hooks.json and pi's extension, this skill in each
  harness, and each `[builds]` file. It never moves or deletes a file. It trusts every
  Codex entry it wrote through `codex app-server` and drops `hooks.state` keys for gone positions;
  `kennel doctor` fails on a kennel entry Codex would skip. `kennel hook list` shows each Claude hook and
  whether it reaches Codex and pi.
- `[contexts.<name>]` in the config gives a `detect` shell command and a `text` or `file`;
  kennel's SessionStart hook injects the text into every Claude, Codex and pi session started
  where `detect` exits 0. `rex` and `wheel` are built in. `kennel context` lists each and
  whether this shell matches it. Edit a context's text in the config, never in a harness file.
- Run `kennel doctor` first when something kennel manages looks wrong; it names the fix
  for each problem, most often `kennel doctor --fix`.
