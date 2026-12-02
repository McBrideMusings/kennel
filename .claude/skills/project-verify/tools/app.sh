#!/bin/bash
# Drives the harness app in headless Chrome against a real kennel mcp in a throwaway HOME. Screenshots go to $1 (default: a temp dir, deleted).
set -u
W=$(cd "$(dirname "$0")/../../../.." && pwd)
OUT=${1:-}; [ -n "$OUT" ] || { OUT=$(mktemp -d); trap 'rm -rf "$OUT"' EXIT; }
mkdir -p "$OUT"
B=$(mktemp -d)
( cd "$W" && go build -o "$B/kennel" . ) || exit 1
export HOME=$(mktemp -d) XDG_DATA_HOME="" KENNEL_HARNESS=""
export KENNEL_CONFIG_DIR="$HOME/.cfg"
mkdir -p "$KENNEL_CONFIG_DIR" "$HOME/.claude" "$HOME/.codex" "$HOME/.pi/agent" "$HOME/src"
printf '[tools.claude]\nbase = "~/.claude"\nshared = []\n[tools.codex]\nbase = "~/.codex"\nshared = []\n[tools.pi]\nbase = "~/.pi/agent"\nshared = []\n' > "$KENNEL_CONFIG_DIR/config.toml"
printf '{\n  "model": "opus"\n}\n' > "$HOME/.claude/settings.json"
printf '#!/bin/bash\necho hi\n' > "$HOME/src/sl.sh"
printf '#!/bin/bash\necho other\n' > "$HOME/src/other.sh"
printf 'secret\n' > "$HOME/secret.txt"
"$B/kennel" vault add "$HOME/src/sl.sh" --kind statusline >/dev/null || exit 1
"$B/kennel" vault add "$HOME/src/other.sh" --kind statusline >/dev/null || exit 1
rm "$HOME/src/other.sh"
node "$W/.claude/skills/project-verify/tools/app.mjs" "$B/kennel" "$W/.claude/skills/project-verify/tools/app-cases.mjs" "$OUT"
code=$?
rm -rf "$B" "$HOME"
exit $code
