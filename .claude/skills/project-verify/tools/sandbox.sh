#!/bin/bash
# Drives every kennel command against a throwaway HOME and checks the output.
set -u
REPO=$(cd "$(dirname "$0")/../../../.." && pwd)
S=$(mktemp -d /var/tmp/kennel-verify.XXXXXX) || exit 1 # `harness recent` drops folders under /tmp, Linux's mktemp default
trap 'rm -rf "$S"' EXIT
BIN=$S/kennel
(cd "$REPO" && go build -o "$BIN" .) || { echo "FAIL build"; exit 1; }
export HOME=$S KENNEL_CONFIG_DIR=$S/.config/kennel
unset CLAUDE_CONFIG_DIR CODEX_HOME PI_CODING_AGENT_DIR XDG_DATA_HOME
fails=0
check() { # check <name> <command...>: passes when the command exits 0
  local name=$1; shift
  if "$@" >/dev/null 2>&1; then echo "PASS $name"; else echo "FAIL $name"; fails=$((fails + 1)); fi
}
edit() { # edit <sed expression> <file>: in place; BSD and GNU sed both take a joined backup suffix
  sed -i.bak "$1" "$2" && rm "$2.bak"
}

mkdir -p "$S/.claude/skills" "$S/.codex/skills" "$S/.pi/agent/skills" "$S/Work/repo" "$KENNEL_CONFIG_DIR"
touch "$S/.claude/CLAUDE.md"
cat > "$KENNEL_CONFIG_DIR/config.toml" <<'EOF'
[tools.claude]
base   = "~/.claude"
shared = ["skills", "CLAUDE.md"]
[tools.codex]
base   = "~/.codex"
shared = ["skills"]
[tools.pi]
base   = "~/.pi/agent"
shared = ["skills"]
[profiles.personal]
[profiles.work]
claude = "~/.claude-work"
codex  = "~/.codex-work"
pi     = "~/.pi-work"
EOF

check "route with a path" "$BIN" route work "$S/Work"
check "route with a duration" "$BIN" route personal "$S/Work/repo/sub" 3d
check "route with a last day" "$BIN" route personal "$S/Work/dated" 2999-01-01
check "route with a weekday ends at midnight after it" bash -c "'$BIN' route personal '$S/Work/wd' wed >/dev/null && '$BIN' route --all | grep -Eq 'Work/wd +→ personal \\(claude\\) \\[until [0-9-]{10} 00:00\\]'"
check "a phrase is refused" bash -c "! '$BIN' route personal '$S/Work/x' tomorrow"
check "billing is refused" bash -c "! '$BIN' route personal '$S/Work/x' billing"
check "a bare folder name is refused with ./" bash -c "cd '$S' && '$BIN' route work Work 2>&1 | grep -q './Work'"
check "unknown profile refused" bash -c "! '$BIN' route nope '$S/Work'"
printf '~/old personal 2000-01-01\n' >> "$KENNEL_CONFIG_DIR/routes"
git -C "$S/Work/repo" init -q && git -C "$S/Work/repo" -c user.name=t -c user.email=t@t commit -q --allow-empty -m init
git -C "$S/Work/repo" worktree add -q "$S/wt"
check "worktree follows its repo" bash -c "cd '$S/wt' && '$BIN' route | grep -q '^profile	work'"
check "env exports work homes" bash -c "cd '$S/Work' && '$BIN' env | grep -q \"CODEX_HOME='$S/.codex-work'\""
check "env exports pi's built-in variable" bash -c "cd '$S/Work' && '$BIN' env | grep -q \"PI_CODING_AGENT_DIR='$S/.pi-work'\""
check "use moves one tool" bash -c "cd '$S/Work/repo' && '$BIN' route personal codex 2h >/dev/null && '$BIN' env | grep -q '^unset CODEX_HOME' && '$BIN' env | grep -q \"CLAUDE_CONFIG_DIR='$S/.claude-work'\""
check "route wrote a tool row on the repo root" grep -Eq "Work/repo personal:codex 20[0-9-]{8}T[0-9:]{8}Z$" "$KENNEL_CONFIG_DIR/routes"
check "which names each tool's profile" bash -c "cd '$S/wt' && '$BIN' route | grep -q '^profile	claude=work codex=personal pi=work$'"
check "route list shows the tool" bash -c "'$BIN' route --all | grep -q 'personal (codex) \[until '"
check "route --clear clears it" bash -c "'$BIN' route --clear '$S/Work/repo' >/dev/null && cd '$S/Work/repo' && '$BIN' env | grep -q \"CODEX_HOME='$S/.codex-work'\""
check "expired route pruned" bash -c "! grep -q '~/old' '$KENNEL_CONFIG_DIR/routes'"
check "outside any route unsets" bash -c "cd '$S' && '$BIN' env | grep -q '^unset CLAUDE_CONFIG_DIR'"
check "outside any route unsets pi" bash -c "cd '$S' && '$BIN' env | grep -q '^unset PI_CODING_AGENT_DIR'"
check "a path after a tool is refused" bash -c "cd '$S/Work/repo' && '$BIN' route work claude ~/x 2>&1 | grep -q 'put the path\|not a tool\|unknown'"
mkdir -p "$S/Plain" "$S/Work/dated"
check "route work / routes an unrouted folder" bash -c "'$BIN' route work / 2d >/dev/null && cd '$S/Plain' && '$BIN' env | grep -q \"CLAUDE_CONFIG_DIR='$S/.claude-work'\""
check "a longer route beats the default" bash -c "cd '$S/Work/dated' && '$BIN' env | grep -q '^unset CLAUDE_CONFIG_DIR'"
check "route --all shows the default" bash -c "'$BIN' route --all | grep -Eq '^  / +→ work \\(pi\\) \\[until '"
check "route --clear / clears the default" bash -c "'$BIN' route --clear / >/dev/null && cd '$S/Plain' && '$BIN' env | grep -q '^unset CLAUDE_CONFIG_DIR'"
check "doctor fails before setup" bash -c "! '$BIN' doctor | grep -q 'claude hooks: .* is current'"
check "doctor --fix creates homes" bash -c "'$BIN' doctor --fix >/dev/null 2>&1; test -d '$S/.codex-work'"
check "link made the symlink" test "$(readlink "$S/.claude-work/skills")" = "$S/.claude/skills"
check "link made pi's symlink" test "$(readlink "$S/.pi-work/skills")" = "$S/.pi/agent/skills"
check "homes lists each profile" bash -c "'$BIN' profile | grep -Eq "^personal +claude .*codex $S/.codex""
check "zsh hook sets and clears" bash -c "zsh -f -c 'export HOME=$S KENNEL_CONFIG_DIR=$KENNEL_CONFIG_DIR; eval \"\$($BIN shell zsh)\"; cd $S/Work; [[ \$CLAUDE_CONFIG_DIR == $S/.claude-work ]] || exit 1; cd $S; [[ -z \${CLAUDE_CONFIG_DIR-} ]]'"
check "doctor --fix writes the setup" bash -c "'$BIN' doctor --fix >/dev/null 2>&1; true"
check "setup wired kennel's edit hook" bash -c "jq -e '.hooks.PostToolUse[] | select(.matcher==\"Edit|Write|MultiEdit\") | .hooks[] | select(.command|endswith(\" hook vault\"))' '$S/.claude/settings.json' >/dev/null"
check "doctor passes with hook vars" bash -c "cd '$S/Work' && eval \"\$('$BIN' env)\" && '$BIN' doctor"
rm "$S/.codex-work/skills" && mkdir "$S/.codex-work/skills"
check "doctor --fix reports a blocked item" bash -c "! '$BIN' doctor --fix >/dev/null 2>&1"
mkdir -p "$S/.claude/skills/diagnose" "$S/.claude/skills/other"
touch "$S/.claude/AGENTS.md"
rm -rf "$S/.codex-work/skills"
check "share plan with no [shares] changes nothing" bash -c "'$BIN' share plan | grep -q 'nothing to do'"
cat >> "$KENNEL_CONFIG_DIR/config.toml" <<'EOF'
[shares.instructions]
source = "~/.claude/AGENTS.md"
links  = ["~/.pi/agent/AGENTS.md"]
[shares.skills]
source = "~/.claude/skills"
into   = "~/.agents/skills"
items  = ["diagnose"]
EOF
check "share plan reports missing" bash -c "'$BIN' share plan | grep -c '^missing' | grep -q '^2$'"
check "share apply links" "$BIN" share apply
check "share linked the file" test "$(readlink "$S/.pi/agent/AGENTS.md")" = "$S/.claude/AGENTS.md"
check "share linked only the listed skill" bash -c "test -L '$S/.agents/skills/diagnose' && ! test -e '$S/.agents/skills/other'"
check "doctor lists shares" bash -c "cd '$S' && '$BIN' doctor | grep -q 'share skills'"
check "share undo removes links" bash -c "'$BIN' share undo && ! test -e '$S/.pi/agent/AGENTS.md'"
echo mine > "$S/.pi/agent/AGENTS.md"
check "share apply reports a blocked file" bash -c "! '$BIN' share apply"
check "blocked file left alone" test "$(cat "$S/.pi/agent/AGENTS.md")" = mine
check "doctor fails on a blocked share" bash -c "cd '$S' && ! '$BIN' doctor"
rm "$S/.pi/agent/AGENTS.md"
"$BIN" share apply >/dev/null
mkdir -p "$S/.claude/skills/dropped"
ln -s "$S/.claude/skills/dropped" "$S/.agents/skills/dropped"
ln -s /elsewhere "$S/.agents/skills/foreign"
echo mine > "$S/.agents/skills/realfile"
check "share plan reports the orphan" bash -c "'$BIN' share plan | grep -q '^orphan    ~/.agents/skills/dropped '"
check "share plan leaves foreign links and real files out" bash -c "! '$BIN' share plan | grep -E '^orphan .*(foreign|realfile)'"
check "doctor fails on an orphan" bash -c "cd '$S' && '$BIN' doctor | grep -q '^FAIL  share skills orphan'"
check "share prune removes the orphan" bash -c "'$BIN' share prune | grep -q '^pruned    ~/.agents/skills/dropped' && ! test -L '$S/.agents/skills/dropped'"
check "prune left the listed link, foreign link and real file" bash -c "test -L '$S/.agents/skills/diagnose' && test \"\$(readlink '$S/.agents/skills/foreign')\" = /elsewhere && test \"\$(cat '$S/.agents/skills/realfile')\" = mine"
check "prune logged" grep -q 'share: pruned .*/.agents/skills/dropped' "$S/.local/state/kennel/kennel.log"
check "share plan <share> shows only that share" bash -c "'$BIN' share plan skills | grep -q diagnose && ! '$BIN' share plan skills | grep -q AGENTS.md"
check "share undo <share> <item> removes only that link" bash -c "'$BIN' share undo skills diagnose && ! test -e '$S/.agents/skills/diagnose' && test -L '$S/.pi/agent/AGENTS.md'"
check "share apply <share> relinks only that share" bash -c "'$BIN' share undo instructions && '$BIN' share apply skills && test -L '$S/.agents/skills/diagnose' && ! test -e '$S/.pi/agent/AGENTS.md'"
check "share undo <unknown> exits 1 naming it" bash -c "'$BIN' share undo nope 2>&1 | grep -q 'shares.nope' && ! '$BIN' share undo nope 2>/dev/null"
check "share undo <share> <unknown item> changes nothing" bash -c "! '$BIN' share undo skills nope 2>/dev/null && test -L '$S/.agents/skills/diagnose'"
cp "$KENNEL_CONFIG_DIR/config.toml" "$S/config.before"
check "share add <share> <item> edits items and links it" bash -c "'$BIN' share add skills dropped && grep -qx 'items  = \[\"diagnose\", \"dropped\"\]' '$KENNEL_CONFIG_DIR/config.toml' && test \"\$(readlink '$S/.agents/skills/dropped')\" = '$S/.claude/skills/dropped'"
check "share rm <share> <item> removes the link, then the item" bash -c "'$BIN' share rm skills dropped && ! test -e '$S/.agents/skills/dropped' && cmp -s '$S/config.before' '$KENNEL_CONFIG_DIR/config.toml'"
check "share add --link links the new path" bash -c "'$BIN' share add instructions --link '~/.codex/AGENTS.md' && grep -qx 'links  = \[\"~/.pi/agent/AGENTS.md\", \"~/.codex/AGENTS.md\"\]' '$KENNEL_CONFIG_DIR/config.toml' && test \"\$(readlink '$S/.codex/AGENTS.md')\" = '$S/.claude/AGENTS.md'"
check "share rm --link removes it" bash -c "'$BIN' share rm instructions --link '$S/.codex/AGENTS.md' && ! test -e '$S/.codex/AGENTS.md' && cmp -s '$S/config.before' '$KENNEL_CONFIG_DIR/config.toml'"
check "share rm refuses to empty a share" bash -c "! '$BIN' share rm skills diagnose 2>/dev/null && test -L '$S/.agents/skills/diagnose' && cmp -s '$S/config.before' '$KENNEL_CONFIG_DIR/config.toml'"
check "share add and rm logged" bash -c "grep -q 'share: added dropped to \[shares.skills\] items' '$S/.local/state/kennel/kennel.log' && grep -q 'share: removed .*/.codex/AGENTS.md -> ' '$S/.local/state/kennel/kennel.log'"
edit 's/^items  = \["diagnose"\]$/items  = "*"/' "$KENNEL_CONFIG_DIR/config.toml"
check "items = \"*\" links every source entry" bash -c "'$BIN' share apply skills && test -L '$S/.agents/skills/other' && test -L '$S/.agents/skills/dropped'"
mkdir -p "$S/.claude/skills/fresh"
check "items = \"*\" links a new entry with no config edit" bash -c "'$BIN' share apply skills | grep -q '^linked    ~/.agents/skills/fresh '"
check "share rm on a \"*\" share writes exclude and removes the link" bash -c "'$BIN' share rm skills other && grep -qx 'exclude = \[\"other\"\]' '$KENNEL_CONFIG_DIR/config.toml' && ! test -e '$S/.agents/skills/other'"
rm -rf "$S/.claude/skills/fresh"
check "doctor flags a link whose source entry is gone" bash -c "cd '$S' && '$BIN' doctor | grep -q '^FAIL  share skills orphan    ~/.agents/skills/fresh '"
check "share prune removes it" bash -c "'$BIN' share prune skills && ! test -L '$S/.agents/skills/fresh' && test -L '$S/.agents/skills/diagnose'"
check "log written" test -s "$S/.local/state/kennel/kennel.log"
REC="$S/.local/state/kennel/links"
"$BIN" share apply >/dev/null
check "share apply records each link" bash -c "grep -qx '$S/.pi/agent/AGENTS.md	$S/.claude/AGENTS.md' '$REC' && grep -q '^$S/.agents/skills/diagnose	' '$REC'"
"$BIN" share add instructions --link '~/.gemini/AGENTS.md' >/dev/null
edit 's|^links  = \["~/.pi/agent/AGENTS.md", "~/.gemini/AGENTS.md"\]$|links  = ["~/.pi/agent/AGENTS.md"]|' "$KENNEL_CONFIG_DIR/config.toml"
check "doctor fails on a file-share link that left config" bash -c "cd '$S' && '$BIN' doctor | grep -q '^FAIL  recorded orphan    ~/.gemini/AGENTS.md → ~/.claude/AGENTS.md'"
check "share prune removes it and its line" bash -c "'$BIN' share prune | grep -q '^pruned    ~/.gemini/AGENTS.md' && ! test -L '$S/.gemini/AGENTS.md' && ! grep -q gemini '$REC' && test -L '$S/.pi/agent/AGENTS.md'"
printf '%s\t%s\n' "$S/.gemini/AGENTS.md" "$S/.claude/AGENTS.md" >> "$REC"
ln -s /elsewhere "$S/.gemini/AGENTS.md"
check "a re-pointed recorded link is left alone, its line dropped" bash -c "cd '$S' && ! '$BIN' doctor | grep -q gemini && '$BIN' share prune >/dev/null && test \"\$(readlink '$S/.gemini/AGENTS.md')\" = /elsewhere && ! grep -q gemini '$REC'"
rm "$REC"
check "share apply records links that already exist" bash -c "'$BIN' share apply >/dev/null && grep -q '^$S/.pi/agent/AGENTS.md	' '$REC'"
(cd "$S/Work" && "$BIN" env > "$S/env.before")
chmod 000 "$REC"
check "kennel env never opens the record" bash -c "cd '$S/Work' && '$BIN' env > '$S/env.after' && test -s '$S/env.after' && cmp -s '$S/env.before' '$S/env.after'"
chmod 644 "$REC"

V=$S/.local/share/kennel
mkdir -p "$S/.claude/skills/recomp" && echo original > "$S/.claude/skills/recomp/SKILL.md"
check "vault add links the original into the vault" bash -c "'$BIN' vault add '$S/.claude/skills/recomp' && test \"\$(readlink '$S/.claude/skills/recomp')\" = '$V/vault/skills/recomp'"
check "vault add put the original in the Trash" test "$(cat "$S/.Trash/recomp/SKILL.md")" = original
check "the vault folder holds no .git" bash -c "! test -e '$V/vault/.git' && test -f '$V/vault.git/HEAD'"
check "the vault has no remote" test -z "$(git --git-dir="$V/vault.git" remote)"
echo edited > "$S/.claude/skills/recomp/SKILL.md"
check "an outside edit is one sweep commit on the next command" bash -c "'$BIN' vault log recomp | head -1 | grep -q 'sweep: skills/recomp/SKILL.md changed outside kennel'"
check "log lists the add under the sweep" bash -c "test \$('$BIN' vault log recomp | wc -l) -eq 2 && '$BIN' vault log recomp | tail -1 | grep -q 'add skills/recomp from ~/.claude/skills/recomp'"
check "show at the add prints the original text" bash -c "test \"\$('$BIN' vault show skills/recomp/SKILL.md@\$('$BIN' vault log recomp | tail -1 | cut -f1))\" = original"
echo agent > "$S/.claude/skills/recomp/SKILL.md"
check "vault commit names the harness and session" bash -c "'$BIN' vault commit --session s1 --harness codex '$S/.claude/skills/recomp/SKILL.md' && '$BIN' vault log recomp | head -1 | grep -q 'edit skills/recomp/SKILL.md (codex session s1)'"
check "vault add refuses a link" bash -c "! '$BIN' vault add '$S/.claude/skills/recomp' 2>/dev/null"
check "vault add logged" grep -q 'vault add: linked .*/.claude/skills/recomp -> ' "$S/.local/state/kennel/kennel.log"

# Sync: this vault seeds an empty home, machine b starts from it, an edit's
# background sync reaches home, a same-line conflict keeps both sides.
HOMEGIT="$S/home.git"
git init -q --bare -b main "$HOMEGIT"
cp "$KENNEL_CONFIG_DIR/config.toml" "$S/config.novault"
printf '\n[vault]\nhome = "%s"\n' "$HOMEGIT" >> "$KENNEL_CONFIG_DIR/config.toml"
check "vault sync seeds an empty home" bash -c "'$BIN' vault sync && git --git-dir='$HOMEGIT' ls-tree -r --name-only main | grep -qx skills/recomp/SKILL.md"
check "a new machine's vault starts from home" bash -c "XDG_DATA_HOME='$S/b' '$BIN' vault ls | grep -q recomp && test -f '$S/b/kennel/vault/skills/recomp/SKILL.md'"
echo "from b" >> "$S/b/kennel/vault/skills/recomp/SKILL.md"
check "an edit's background sync reaches home" bash -c "XDG_DATA_HOME='$S/b' '$BIN' vault commit --session s2 --harness claude '$S/b/kennel/vault/skills/recomp/SKILL.md' && for i in \$(seq 50); do git --git-dir='$HOMEGIT' show main:skills/recomp/SKILL.md | grep -q 'from b' && exit 0; sleep 0.1; done; exit 1"
printf 'a line\n' > "$V/vault/skills/recomp/SKILL.md"
printf 'b line\n' > "$S/b/kennel/vault/skills/recomp/SKILL.md"
check "same-line edits: home's kept, this machine's saved" bash -c "XDG_DATA_HOME='$S/b' '$BIN' vault sync >/dev/null && '$BIN' vault sync 2>&1 | grep -q 'conflict in skills/recomp/SKILL.md' && test \"\$(cat '$V/vault/skills/recomp/SKILL.md')\" = 'b line' && grep -qx 'a line' '$V'/vault/.conflicts/*/skills/recomp/SKILL.md"
check "doctor lists the conflict copy without the network" bash -c "'$BIN' doctor 2>/dev/null | grep -q 'conflict copy .*/.conflicts/.*/skills/recomp/SKILL.md'"
check "home never holds .conflicts" bash -c "! git --git-dir='$HOMEGIT' ls-tree -r --name-only main | grep -q '^.conflicts'"
# Join: machine c has its own HOME and a real recomp folder that differs from
# the vault's; join links nothing, install refuses the variant, a hook c links
# never appears on this machine after a sync.
C="$S/c"
mkdir -p "$C/.cfg" "$C/.claude/skills/recomp" "$C/src"
printf '[tools.claude]\nbase = "~/.claude"\nshared = []\n' > "$C/.cfg/config.toml"
echo "c's own recomp" > "$C/.claude/skills/recomp/SKILL.md"
printf '#!/bin/sh\nexit 0\n' > "$C/src/guard.sh"
onc() { HOME="$C" KENNEL_CONFIG_DIR="$C/.cfg" "$BIN" "$@"; }
check "vault join starts c's vault from home and links nothing" bash -c "$(declare -f onc); C='$C' BIN='$BIN' onc vault join '$HOMEGIT' | grep -q 'none linked' && test -f '$C/.local/share/kennel/vault/skills/recomp/SKILL.md' && test \"\$(cat '$C/.claude/skills/recomp/SKILL.md')\" = \"c's own recomp\" && grep -q '^home = \"$HOMEGIT\"' '$C/.cfg/config.toml'"
check "vault install refuses a per-machine variant, naming the file" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; ! onc vault install recomp claude 2>'$S/c.err' && grep -q 'recomp/SKILL.md' '$S/c.err' && test ! -L '$C/.claude/skills/recomp'"
check "vault install links a hook into Claude's hooks" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc vault add '$C/src/guard.sh' --kind hook >/dev/null && onc vault install hooks/guard.sh claude >/dev/null && test \"\$(readlink '$C/.claude/hooks/guard.sh')\" = '$C/.local/share/kennel/vault/hooks/guard.sh'"
check "vault install refuses a hook into codex with its compat cell" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; ! onc vault install hooks/guard.sh codex 2>'$S/c.err' && grep -q 'hook in codex: generates: ' '$S/c.err'"
check "vault ls says where c links each item" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc vault ls | grep -A1 '^hooks/guard.sh  linked:' | grep -q '~/.claude/hooks/guard.sh  (claude)' && onc vault ls | grep -q '^skills/recomp  not linked'"
check "this machine's sync brings the hook, never a link to it" bash -c "'$BIN' vault sync >/dev/null && test -f '$V/vault/hooks/guard.sh' && test ! -e '$S/.claude/hooks/guard.sh'"
# Builds: a recipe made here builds a file on c after c's sync. A hand-written
# file, or a built file edited since, is never moved by a sync, only by kennel
# build, which puts it in the Trash and leaves the snippet alone. A snippet
# edited on c reaches this machine's built file on its next sync.
printf '## Shared\nshared rule\n' > "$S/src-shared.md"
printf '# machine\n@snippets/src-shared.md\nmachine text\n' > "$S/m.md"
"$BIN" vault add "$S/src-shared.md" >/dev/null && "$BIN" vault add "$S/m.md" --kind recipe >/dev/null
printf '\n[builds]\n"~/.claude/BUILT.md" = "recipes/m.md"\n' >> "$KENNEL_CONFIG_DIR/config.toml"
check "kennel build writes the file from the recipe" bash -c "'$BIN' build | grep -qF 'wrote ~/.claude/BUILT.md from recipes/m.md' && grep -qx 'shared rule' '$S/.claude/BUILT.md' && grep -qx 'machine text' '$S/.claude/BUILT.md' && ! grep -qF '<!-- kennel' '$S/.claude/BUILT.md'"
check "doctor passes the build" bash -c "cd '$S/Work' && '$BIN' doctor 2>/dev/null | grep -qF 'ok    ~/.claude/BUILT.md is built from recipes/m.md'"
check "vault rm refuses a snippet a recipe includes" bash -c "rm '$S/src-shared.md' && '$BIN' vault rm snippets/src-shared.md 2>&1 | grep -q 'still used by' && test -f '$V/vault/snippets/src-shared.md'"
"$BIN" vault sync >/dev/null 2>&1
echo "c's own notes" > "$C/.claude/CLAUDE.md"
printf '\n[builds]\n"~/.claude/CLAUDE.md" = "recipes/m.md"\n' >> "$C/.cfg/config.toml"
check "c's sync leaves its hand-written file and doctor names it" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc vault sync >/dev/null 2>&1; grep -qx \"c's own notes\" '$C/.claude/CLAUDE.md' && cd '$C' && onc doctor 2>/dev/null | grep -qF 'FAIL  ~/.claude/CLAUDE.md was not written by \`kennel build\`'"
check "c's kennel build moves it to the Trash and builds" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc build | grep -qF 'moved ~/.claude/CLAUDE.md to ~/.Trash/' && grep -qx 'shared rule' '$C/.claude/CLAUDE.md' && grep -qx \"c's own notes\" '$C/.Trash/CLAUDE.md'"
edit 's/^shared rule$/shared rule, edited on c/' "$C/.claude/CLAUDE.md"
check "c's sync leaves its edited built file and doctor names it" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc vault sync >/dev/null 2>&1; grep -qx 'shared rule, edited on c' '$C/.claude/CLAUDE.md' && cd '$C' && onc doctor 2>/dev/null | grep -qF 'FAIL  ~/.claude/CLAUDE.md was not written by \`kennel build\`, or was edited since'"
check "c's kennel build moves the edited file to the Trash and leaves the snippet" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc build | grep -qF 'moved ~/.claude/CLAUDE.md to ~/.Trash/' && grep -qx 'shared rule' '$C/.claude/CLAUDE.md' && grep -rqx 'shared rule, edited on c' '$C/.Trash' && grep -qx 'shared rule' '$C/.local/share/kennel/vault/snippets/src-shared.md'"
edit 's/^shared rule$/shared rule, new on c/' "$C/.local/share/kennel/vault/snippets/src-shared.md"
check "a snippet edited on c reaches this machine's built file by sync" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc vault sync >/dev/null 2>&1; '$BIN' vault sync >/dev/null 2>&1; grep -qx 'shared rule, new on c' '$S/.claude/BUILT.md' && grep -qx 'machine text' '$S/.claude/BUILT.md'"
# Removed items: this machine removes the hook c linked; c's sync, status and
# doctor each name c's link and the unlink that keeps a copy.
check "vault rm on this machine removes a hook only c links" bash -c "'$BIN' vault rm hooks/guard.sh >/dev/null && '$BIN' vault sync >/dev/null && ! git --git-dir='$HOMEGIT' ls-tree -r --name-only main | grep -qx hooks/guard.sh"
check "c's sync names its link to the removed hook" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc vault sync 2>&1 | grep -qF '~/.claude/hooks/guard.sh links to hooks/guard.sh, which the vault no longer holds; \`kennel vault unlink ~/.claude/hooks/guard.sh\` keeps a copy'"
check "c's doctor lists the dangling link" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc doctor 2>/dev/null | grep -qF '~/.claude/hooks/guard.sh links to hooks/guard.sh'"
check "c's doctor fails the link and names unlink" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; cd '$C' && onc doctor 2>/dev/null | grep -qF 'FAIL  ~/.claude/hooks/guard.sh links to hooks/guard.sh, which the vault no longer holds; \`kennel vault unlink ~/.claude/hooks/guard.sh\` keeps a copy'"
check "c's unlink keeps the removed hook as a file" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc vault unlink '$C/.claude/hooks/guard.sh' >/dev/null && test -f '$C/.claude/hooks/guard.sh' && test ! -L '$C/.claude/hooks/guard.sh' && grep -qx 'exit 0' '$C/.claude/hooks/guard.sh'"
# Profile-owned folders: install --profile moves an item to work's own home and
# records it; doctor --fix turns a link into the base into a folder of its own.
printf '[profiles.work]\nclaude = "~/.claude-work"\n' >> "$C/.cfg/config.toml"
mkdir -p "$C/.claude-work"
check "vault install --profile work links work's own skills and records it" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; onc vault install recomp claude --profile work >/dev/null && test \"\$(readlink '$C/.claude-work/skills/recomp')\" = '$C/.local/share/kennel/vault/skills/recomp' && test ! -L '$C/.claude/skills/recomp' && grep -qx '\"skills/recomp\" = \"claude/work\"' '$C/.cfg/config.toml'"
check "doctor --fix makes a base link in a profile home a folder of its own" bash -c "$(declare -f onc); C='$C' BIN='$BIN'; mkdir -p '$C/.claude/agents' && echo a > '$C/.claude/agents/x.md' && ln -s '$C/.claude/agents' '$C/.claude-work/agents' && onc doctor --fix >/dev/null 2>&1; test -d '$C/.claude-work/agents' && test ! -L '$C/.claude-work/agents' && test -f '$C/.claude-work/agents/x.md' && test -f '$C/.claude/agents/x.md'"
edit "s|^home = .*|home = \"$S/missing.git\"|" "$KENNEL_CONFIG_DIR/config.toml"
check "home unreachable: other commands carry on, vault sync exits 1" bash -c "'$BIN' vault ls >/dev/null 2>&1 && ! '$BIN' vault sync 2>/dev/null"
check "sync logged" grep -q 'vault sync: .* pulled [0-9]* commits, pushed [0-9]*' "$S/.local/state/kennel/kennel.log"
cp "$S/config.novault" "$KENNEL_CONFIG_DIR/config.toml"

mcp() { # mcp <last id> <request JSON>...: one stdio session into $S/mcp.out, initialize first;
  # replies come in any order, so stdin stays open until ids 1 to <last> are all in the file, up to 30 seconds
  local last=$1; shift
  : > "$S/mcp.out"
  { printf '%s\n' '{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"verify","version":"0"}}}' '{"jsonrpc":"2.0","method":"notifications/initialized"}' "$@"
    for _ in $(seq 300); do [ "$(grep -cE "\"id\":([1-9][0-9]*)," "$S/mcp.out")" -ge "$last" ] && break; sleep 0.1; done; } | "$BIN" mcp >> "$S/mcp.out"
}
mcp 5 '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness","arguments":{}}}' \
  '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness","arguments":{"directory":"'"$S/Work/repo"'"}}}' \
  '{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"ui://kennel/harness"}}' \
  '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"kennel","arguments":{"args":["route","--clear","~/Work"]}}}'
check "mcp harness tool names its app" grep -q '"ui":{"resourceUri":"ui://kennel/harness"}' "$S/mcp.out"
check "mcp harness with no arguments is Global and Claude" bash -c "grep '\"id\":2,' '$S/mcp.out' | grep -q 'Opened kennel harness: global claude'"
check "mcp harness with a routed folder is that project and profile" bash -c "grep '\"id\":3,' '$S/mcp.out' | grep -q 'Opened kennel harness: [^,]*/Work/repo, claude, profile work'"
check "mcp app page is an MCP App with marked inlined" bash -c "grep '\"id\":4,' '$S/mcp.out' | grep 'text/html;profile=mcp-app' | grep -q 'marked v'"
check "mcp kennel tool refuses a command that writes" bash -c "grep '\"id\":5,' '$S/mcp.out' | grep -q 'not a command the app runs' && grep -q '^~/Work work' '$KENNEL_CONFIG_DIR/routes'"
mkdir -p "$S/.claude/projects/-x" "$S/tmp"
printf '{"cwd":"%s"}\n' "$S/Work/repo" > "$S/.claude/projects/-x/s.jsonl"
check "harness recent lists a session's folder" bash -c "TMPDIR='$S/tmp' '$BIN' harness recent | grep -qx '~/Work/repo'"

cp "$KENNEL_CONFIG_DIR/config.toml" "$S/config.profiles"
printf '[profiles.solo]\nclaude = { home = "~/.claude-solo", shared = ["skills"] }\n' >> "$KENNEL_CONFIG_DIR/config.toml"
check "a profile's own shared list links only its items" bash -c "'$BIN' doctor --fix >/dev/null 2>&1; test -L '$S/.claude-solo/skills' && ! test -e '$S/.claude-solo/CLAUDE.md' && test -L '$S/.claude-work/CLAUDE.md'"
(cd "$S/Work" && "$BIN" env > "$S/env.strings")
edit 's|^claude = "~/.claude-work"$|claude = { home = "~/.claude-work", shared = ["skills"] }|' "$KENNEL_CONFIG_DIR/config.toml"
check "kennel env is byte-identical with the table form" bash -c "cd '$S/Work' && '$BIN' env | cmp -s - '$S/env.strings'"
check "doctor --fix gives the profile its own copy of an item it stopped sharing" bash -c "'$BIN' doctor --fix >/dev/null 2>&1; test -f '$S/.claude-work/CLAUDE.md' && test ! -L '$S/.claude-work/CLAUDE.md' && cmp -s '$S/.claude-work/CLAUDE.md' '$S/.claude/CLAUDE.md' && test -f '$S/.claude/CLAUDE.md'"
check "doctor reports no unshared link after the fix" bash -c "cd '$S/Work' && ! '$BIN' doctor | grep -q 'unshared'"
printf '[profiles.bad]\ncodex = { home = "~/.codex-bad" }\n' >> "$KENNEL_CONFIG_DIR/config.toml"
check "a profile table missing shared fails to load naming it" bash -c "'$BIN' route 2>&1 | grep -q '\[profiles.bad\] codex needs both' && ! '$BIN' route >/dev/null 2>&1"
cp "$S/config.profiles" "$KENNEL_CONFIG_DIR/config.toml"

[ "$fails" -eq 0 ]
