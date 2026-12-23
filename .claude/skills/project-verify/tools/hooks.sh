#!/usr/bin/env bash
# Drives the hook wrapper over this machine's real Claude hook scripts (from the kennel vault, linked
# into ~/.claude/hooks or not) and checks apply in a throwaway HOME seeded with copies of the real
# hooks.json and settings.json. Real files are only read. Exits 1 when any case fails.
set -uo pipefail
REPO=$(cd "$(dirname "$0")/../../../.." && pwd); B=$(mktemp -d); trap 'rm -rf "$B"' EXIT; K=$B/kennel; (cd "$REPO" && go build -o "$K" .) || { echo "FAIL build"; exit 1; }
H=$HOME
VH=$H/.local/share/kennel/vault/hooks
fails=0
pass() { echo "PASS $*"; }
fail() { echo "FAIL $*"; fails=$((fails + 1)); }

echo "== 1. no-ai-attribution under a Codex PreToolUse payload (real script, real config)"
p=$(jq -nc --arg cwd "$H/Projects/kennel" '{hook_event_name:"PreToolUse",tool_name:"Bash",cwd:$cwd,session_id:"x",turn_id:"t",tool_input:{command:"git commit -m \"fix it\n\nCo-Authored-By: Claude <noreply@anthropic.com>\""}}')
out=$(printf '%s' "$p" | "$K" hook codex -- bash "$VH/no-ai-attribution.sh"); rc=$?
echo "$out" | head -c 300; echo; echo "exit $rc"
echo "$out" | jq -e '.hookSpecificOutput.permissionDecision=="deny"' >/dev/null && pass "attribution denied" || fail "attribution not denied"
p2=$(jq -nc --arg cwd "$H/Projects/kennel" '{hook_event_name:"PreToolUse",tool_name:"Bash",cwd:$cwd,tool_input:{command:"git commit -m \"fix it\""}}')
out=$(printf '%s' "$p2" | "$K" hook codex -- bash "$VH/no-ai-attribution.sh")
[ -z "$out" ] && pass "clean commit passes (empty output)" || fail "clean commit got: $out"

echo "== 2. real ask hook under Codex becomes deny"
p=$(jq -nc --arg cwd "$H/Projects/kennel" '{hook_event_name:"PreToolUse",tool_name:"Bash",cwd:$cwd,tool_input:{command:"npm install left-pad"}}')
raw=$(printf '%s' "$p" | bash "$VH/new-dependency-ask.sh")
out=$(printf '%s' "$p" | "$K" hook codex -- bash "$VH/new-dependency-ask.sh")
echo "raw:     $(echo "$raw" | jq -c .hookSpecificOutput 2>/dev/null)"
echo "wrapped: $(echo "$out" | jq -c .hookSpecificOutput 2>/dev/null)"
[ "$(echo "$raw" | jq -r .hookSpecificOutput.permissionDecisionReason)" = "$(echo "$out" | jq -r .hookSpecificOutput.permissionDecisionReason)" ] && \
  [ "$(echo "$out" | jq -r .hookSpecificOutput.permissionDecision)" = deny ] && pass "ask -> deny, same reason" || fail "ask conversion"

echo "== 3. rewrite hook under Codex becomes deny naming the rewrite"
p=$(jq -nc --arg cwd "$H/Projects/kennel" '{hook_event_name:"PreToolUse",tool_name:"Bash",cwd:$cwd,tool_input:{command:"cd /tmp && ls"}}')
out=$(printf '%s' "$p" | "$K" hook codex -- bash "$VH/no-escaping-cd-guard.sh")
echo "$out" | jq -c .hookSpecificOutput
echo "$out" | jq -e '.hookSpecificOutput.permissionDecision=="deny" and (.hookSpecificOutput.updatedInput==null)' >/dev/null && pass "rewrite -> deny" || fail "rewrite"

echo "== 4. apply_patch over two files with the real admin-skill-pointer (adapter)"
patch=$'*** Begin Patch\n*** Update File: README.md\n@@\n-a\n+b\n*** Update File: admin.toml\n@@\n-a\n+b\n*** End Patch\n'
p=$(jq -nc --arg cwd "$H/Projects/kennel" --arg c "$patch" '{hook_event_name:"PreToolUse",tool_name:"apply_patch",cwd:$cwd,tool_input:{command:$c}}')
out=$(printf '%s' "$p" | "$K" hook codex -- bash "$VH/admin-skill-pointer.sh")
echo "$out" | jq -c .hookSpecificOutput
echo "$out" | grep -q 'admin.toml' && pass "second file of the patch reached the path hook" || fail "patch split"

echo "== 5. pi: bash payload through the real no-brace-refspec guard"
p=$(jq -nc --arg cwd "$H/Projects/kennel" '{hook_event_name:"PreToolUse",tool_name:"bash",cwd:$cwd,tool_input:{command:"git log @{u}"}}')
out=$(printf '%s' "$p" | "$K" hook pi -- bash "$VH/no-brace-refspec-guard.sh")
echo "$out" | head -c 200; echo
echo "$out" | jq -e '.decision=="deny"' >/dev/null && pass "pi deny" || fail "pi deny"

echo "== 6. env: CLAUDE_PROJECT_DIR and CLAUDE_HOME from the payload cwd"
for d in "$H/Projects/kennel" "$H/Work"; do
  p=$(jq -nc --arg cwd "$d" '{hook_event_name:"PreToolUse",tool_name:"Bash",cwd:$cwd,tool_input:{command:"x"}}')
  printf '%s' "$p" | "$K" hook codex -- bash -c 'echo "PROJECT=$CLAUDE_PROJECT_DIR HOME_=$CLAUDE_HOME" >&2' 2>&1
done

echo "== 7. sandbox HOME with copies of the real hooks.json and settings.json"
S=$(mktemp -d)
mkdir -p "$S/.claude" "$S/.codex" "$S/.cfg" "$S/.pi/agent/extensions"
cp "$H/.claude/settings.json" "$S/.claude/"; ln -s "$H/.claude/hooks" "$S/.claude/hooks"
# an entry kennel did not write, so the foreign-entry case has one on every machine
jq '.hooks.PreToolUse += [{matcher:"Bash",hooks:[{type:"command",command:"python3 /opt/foreign-entry.py"}]}]' "$H/.codex/hooks.json" > "$S/.codex/hooks.json"; cp "$S/.codex/hooks.json" "$S/codex-before.json"
cp "$H/.pi/agent/extensions/loop-guard.ts" "$S/.pi/agent/extensions/"
printf '[tools.claude]\nbase="~/.claude"\nshared=[]\n[tools.codex]\nbase="~/.codex"\nshared=[]\n[contexts.rex]\ntext=""\n' > "$S/.cfg/config.toml"
before=$(cd "$S" && find .codex .pi -type f -not -path '*/skills/kennel/*' -exec cksum {} +)
HOME=$S KENNEL_CONFIG_DIR=$S/.cfg "$K" doctor --fix >/dev/null 2>&1
after=$(cd "$S" && find .codex .pi -type f -not -path '*/skills/kennel/*' -exec cksum {} +)
[ "$before" = "$after" ] && pass "opt-in off, no context text: .codex hooks and .pi extensions byte-identical" || fail "opt-in off changed files"
for d in .claude/skills .codex/skills .pi/agent/skills; do
  cmp -s "$S/$d/kennel/SKILL.md" "$(dirname "$0")/../../../../skill/SKILL.md" && pass "kennel skill written to $d" || fail "kennel skill missing in $d"
done
n=$(jq '[.hooks.PostToolUse[]? | select(.matcher=="Edit|Write|MultiEdit") | .hooks[] | select(.command|endswith(" hook vault"))] | length' "$S/.claude/settings.json")
[ "$n" = 1 ] && pass "settings.json carries kennel's edit hook once" || fail "kennel edit hook count $n"
o1=$(jq -c 'del(.hooks)' "$H/.claude/settings.json"); o2=$(jq -c 'del(.hooks)' "$S/.claude/settings.json")
[ "$o1" = "$o2" ] && pass "every other settings.json key unchanged" || fail "setup changed other settings keys"
printf '[hooks]\ncodex=true\npi=true\n' >> "$S/.cfg/config.toml"
HOME=$S KENNEL_CONFIG_DIR=$S/.cfg "$K" doctor --fix >/dev/null 2>&1
s1=$(cksum "$S/.codex/hooks.json")
HOME=$S KENNEL_CONFIG_DIR=$S/.cfg "$K" doctor --fix >/dev/null 2>&1
s2=$(cksum "$S/.codex/hooks.json")
[ "$s1" = "$s2" ] && pass "second fix byte-identical" || fail "second fix changed"
for f in foreign-entry.py 'herdr-agent-state.sh session' 'github-owner.py'; do
  a=$(jq -c --arg f "$f" '[.hooks[][] | .hooks[] | select(.command|contains($f))]' "$S/codex-before.json")
  [ "$a" = "[]" ] && [ "$f" != foreign-entry.py ] && { echo "SKIP foreign entry not on this machine: $f"; continue; }
  b=$(jq -c --arg f "$f" '[.hooks[][] | .hooks[] | select(.command|contains($f))]' "$S/.codex/hooks.json")
  [ "$a" != "[]" ] && [ "$a" = "$b" ] && pass "foreign entry unchanged: $f" || fail "foreign entry changed: $f"
done
echo "groups per event: $(jq -c '.hooks | map_values(length)' "$S/.codex/hooks.json")"
echo "handlers generated: $(jq '[.hooks[][] | .hooks[] | select(.command|contains(" hook codex -- "))] | length' "$S/.codex/hooks.json")"
echo "raw ~/.claude/hooks handlers left: $(jq '[.hooks[][] | .hooks[] | select((.command|contains("/.claude/hooks/")) and (.command|contains(" hook codex -- ")|not))] | length' "$S/.codex/hooks.json")"
ls "$S/.pi/agent/extensions"
HOME=$S KENNEL_CONFIG_DIR=$S/.cfg "$K" doctor 2>&1 | sed -n '/^Setup/,/^Routes/p'
rm -rf "$S"

echo "== 8. the generated pi extension, loaded with pi's own jiti, against the real hook list plus the broad-kill guard"
# pi's own script, which jiti resolves from: the managed install's current release, else the
# first pi on PATH that is a script and not a launcher such as Wheel's.
PI_JS=
while IFS= read -r c; do
  c=$(realpath "$c" 2>/dev/null) && [[ $c == *.js ]] && { PI_JS=$c; break; }
done < <(echo "$H/.pi/agent/install/releases/$(cat "$H/.pi/agent/install/current-version" 2>/dev/null)/node_modules/.bin/pi"; type -ap pi)
[ -n "$PI_JS" ] && echo "pi: $PI_JS" || echo "no installed pi found: the pi extension cases fail"
S=$(mktemp -d); mkdir -p "$S/.claude/hooks" "$S/.cfg"
# the broad-kill case needs its guard, which not every machine wires; kennel lists only scripts under ~/.claude/hooks
ln -s "$H/.claude/hooks/"* "$S/.claude/hooks/"; ln -sf "$VH/no-broad-kill-guard.sh" "$S/.claude/hooks/"
jq '.hooks.PreToolUse += [{matcher:"Bash",hooks:[{type:"command",command:"bash ~/.claude/hooks/no-broad-kill-guard.sh"}]}]' "$H/.claude/settings.json" > "$S/.claude/settings.json"
printf '[tools.claude]\nbase="~/.claude"\nshared=[]\n[hooks]\npi=true\n' > "$S/.cfg/config.toml"
HOME=$S KENNEL_CONFIG_DIR=$S/.cfg "$K" doctor --fix >/dev/null 2>&1
out=$(HOME=$S KENNEL_CONFIG_DIR=$S/.cfg PI_JS=$PI_JS node "$(dirname "$0")/pi-harness.mjs" "$S/.pi/agent/extensions/kennel-hooks.ts" 2>&1); echo "$out"
echo "$out" | grep -q '^broad kill -> {"block":true' && echo "$out" | grep -q '^ls -> undefined' && pass "pi extension blocks a guarded call and passes ls" || fail "pi extension"
out=$(KENNEL_CONFIG_DIR=/nonexistent PI_JS=$PI_JS node "$(dirname "$0")/pi-harness.mjs" "$S/.pi/agent/extensions/kennel-hooks.ts" 2>&1)
echo "$out" | grep -q '^ls -> {"block":true' && pass "pi extension blocks every call when the list fails" || fail "pi fail-closed"
rm -rf "$S"

echo "== 9. the generated pi extension puts pi's session id in every hook payload"
S=$(mktemp -d); mkdir -p "$S/.claude/hooks" "$S/.cfg" "$S/work"
printf '#!/bin/sh\n# kennel-hook: portable\ncat >> "%s/payloads.jsonl"; echo >> "%s/payloads.jsonl"\n' "$S" "$S" > "$S/.claude/hooks/capture.sh"
jq -n --arg c "sh $S/.claude/hooks/capture.sh" '{hooks:{PreToolUse:[{matcher:"Bash",hooks:[{type:"command",command:$c}]}],PostToolUse:[{matcher:"Bash",hooks:[{type:"command",command:$c}]}]}}' > "$S/.claude/settings.json"
printf '[tools.claude]\nbase="%s/.claude"\nshared=[]\n[hooks]\npi=true\n' "$S" > "$S/.cfg/config.toml"
HOME=$S KENNEL_CONFIG_DIR=$S/.cfg "$K" doctor --fix >/dev/null 2>&1
HOME=$S KENNEL_CONFIG_DIR=$S/.cfg PI_CWD=$S/work PI_JS=$PI_JS node "$(dirname "$0")/pi-harness.mjs" "$S/.pi/agent/extensions/kennel-hooks.ts" >/dev/null 2>&1
ids=$(jq -rs 'map("\(.hook_event_name) \(.session_id)") | join(", ")' "$S/payloads.jsonl" 2>&1); echo "payloads: $ids"
[ "$ids" = "PreToolUse 019a-pi-harness, PreToolUse 019a-pi-harness, PreToolUse 019a-pi-harness, PostToolUse 019a-pi-harness" ] && pass "every pi payload carries the session id" || fail "pi payload session id"
rm -rf "$S"
[ "$fails" = 0 ] || { echo "$fails case(s) FAILED"; exit 1; }
