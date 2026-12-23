---
name: project-swarm
description: "kennel: how swarm workers build and test it side by side — heavy commands, the cheap check, shared caches, per-worker throwaway HOME and KENNEL_CONFIG_DIR. Read before the first build or test in a swarm worktree."
---

# kennel swarm worker

- **Heavy commands:** `just test` (`go vet` + `go test`) takes about 20 seconds on an idle
  machine and minutes on a loaded one; its limit is 30 minutes. While editing, run only the
  tests you touch (`just test -run <name>`), and the full suite once before the commit.
- **Shared, never touch:** the real `~/.config/kennel/`, `~/.local/share/kennel/` (the
  vault), `~/.zshrc`, `~/go/bin/kennel` and every profile home. `just install`, `kennel doctor --fix`
  and `kennel vault add` without a sandbox write to them, and `just install` also replaces
  `~/go/bin/kennel` on every host in `.env`'s `KENNEL_HOSTS`, so a worker never runs any of them.
- **Each worker's own:** a throwaway `HOME` and `KENNEL_CONFIG_DIR`. The Go tests set
  both; `bash .claude/skills/project-verify/tools/sandbox.sh` makes its own and deletes it.
- Build into the worktree or a temp dir (`go build -o <dir>/kennel .`), never `go install`.
