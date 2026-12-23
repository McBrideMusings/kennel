---
name: project-verify
description: "kennel: prove a change works on the real CLI — routing, expiry, worktrees, profile links, shares, doctor and the live zsh, bash and fish hooks — against a throwaway HOME, then read this Mac's real state. Read before reporting any change to kennel works."
---

# Verify kennel

1. `just test` — vet and the Go tests pass.
2. `bash .claude/skills/project-verify/tools/sandbox.sh` — builds the binary and drives every
   command against a throwaway `HOME`. A pass prints `PASS` on every line and exits 0; it
   deletes its sandbox. Its vault cases hold the per-item model: only linked items sync, a
   joining machine links nothing and keeps its own folders, and a link to an item another
   machine removed shows in that sync and in `kennel doctor`. Its build cases
   carry a recipe to a second machine, move its hand-written file and its edited built file to
   the Trash only on `kennel build`, and carry a snippet edited there through home into this
   machine's rebuilt file.
3. `bash .claude/skills/project-verify/tools/hooks.sh` — runs this machine's real hook scripts (their vault copies, wired or not) through
   `kennel hook codex|pi` (attribution deny, ask→deny, rewrite→deny, a two-file apply_patch,
   a pi deny), then `kennel doctor --fix` in a throwaway HOME seeded with copies of the real
   `~/.codex/hooks.json` and `~/.claude/settings.json`: opt-in off leaves Codex's hooks and
   pi's extensions alone, the kennel skill lands in all three skills folders, settings.json
   carries kennel's edit hook once with every other key unchanged, a second apply is byte-identical, and a foreign Codex entry survives (herdr's and github-owner's too, `SKIP` where the machine has none); last it loads the
   generated pi extension with pi's own jiti and fires its handlers, and checks a hook's payload
   carries the session id pi's `sessionManager` gives. No `FAIL` line, exit 0.
4. `KENNEL_FISH=<fish binary> bash .claude/skills/project-verify/tools/shells.sh` — sources
   `kennel shell bash` in `/bin/bash` (3.2) and Homebrew bash and `kennel shell fish` in fish,
   cds into two routed directories (one home holding `'` and `\`) and out, and checks the
   variable after each cd and after a `kennel route` through the wrapper. bash runs
   interactive under `set -u` with PROMPT_COMMAND unset, a string and an array, plus
   `cd dir && cmd` in `bash -c`, a `builtin cd` only the prompt sees, `$?` kept across the
   hook and a failed cd, and an existing `cd` function left alone. Every line `PASS`, exit 0.
   With no fish binary, or no bash 5.1+ for the array cases, those lines print `SKIP` and it
   exits 3: that is an unrun case, not a pass. fish is not
   installed on this Mac; extract Homebrew's bottle without installing it:
   `brew fetch --force-bottle fish`, untar `brew --cache --force-bottle fish` into
   `/private/tmp/claude/kennel/fish`, `install_name_tool -change` both
   `@@HOMEBREW_PREFIX@@/opt/pcre2/lib/libpcre2-{8,32}.0.dylib` to `/opt/homebrew/opt/pcre2/lib/…`,
   then `codesign -f -s -` the binary.
5. `bash .claude/skills/project-verify/tools/app.sh [<screenshot dir>]` — for any change to
   `app/harness.html` or `mcp.go`. `app.mjs` serves a host page that frames the app and answers
   its `tools/call` through a real `kennel mcp`, and loads it in headless Chrome over the
   DevTools protocol, so nothing opens on screen. `app-cases.mjs` clicks through Vault › Status
   lines (Add installs, Remove asks then runs `vault rm`), Harness › Status line (the script,
   the vault mark, its commits), Codex and pi's unsupported reason, and the tool refusing an
   unlisted path. Every line `PASS`, exit 0; look at the screenshots when the layout changed.
6. Real machine, read-only:
   - `kennel doctor` from `~/Work` exits 0, every line `ok`.
   - `kennel hook list` lists every wired Claude hook with its tag and where it goes; it
     exits 0 (1 means a script is unreadable or carries an unknown tag). `kennel doctor`'s
     Setup section shows each file kennel writes as current, and its Plugins section shows each
   plugin in a Claude skills folder (`relay`) loaded as `<name>@skills-dir` in every Claude home.
   - `cd ~/Work/<any repo> && kennel route` prints `profile work` and both work homes;
     `cd ~/Projects && kennel route` prints `(no route)`.
   - `zsh -i -c 'cd ~/Work; echo $CODEX_HOME'` prints `~/.codex-work` expanded.
   - `CODEX_HOME=~/.codex-work codex login status` reports the work login (or
     `Not logged in` before the first login), and plain `codex login status` the personal one.

Logs: the `project-logs` skill.
