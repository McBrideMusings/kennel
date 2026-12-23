# kennel

Go CLI that routes directories to coding-agent profiles; see README.md for the model.

- One package, `main`. `config.go` loads and validates config.toml, `routes.go` owns the
  routes file and resolution, `route.go` is `kennel route` (assign, `--clear`, show, `--all`), `profile.go` is `kennel profile` (list, `add`, `set`, `rm`), `status.go` is `kennel status`, `when.go` parses expiry durations and last days, `link.go` checks and creates
  profile symlinks and share links, `record.go` keeps the links record of share links kennel
  made, `shareedit.go` holds `share add` and `share rm`, which
  rewrite config.toml through `tomledit.go`'s line editors (one share array, one table entry: `[copied]`, `[installed]` and `[vault] home`), `hooks.go` generates Codex and pi hook files from Claude's hook list, `codextrust.go` has `codex app-server` trust the Codex entries kennel wrote and doctor check them, `install.go` holds the `[installed]` record, per-profile `vault install`, and the `doctor --fix` step that turns a profile's links into the base into its own folders, `hookreg.go` registers a hook in a profile's `settings.json`, `setup.go` plans and writes kennel's own hooks (into the base and each profile home that owns the file) into Claude's settings.json, those generated files and the embedded `skill/SKILL.md` into each harness (`kennel doctor --fix` runs it),
  `hookrun.go` is the `kennel hook` wrapper, `vault.go` holds the vault store and `kennel vault`, `vaultcopy.go` its install, rm, copy and update, `vaultls.go` its ls and unlink, `vaultvenv.go` the uv venvs built for skills that declare `requirements.txt`, `plugin.go` the Claude plugins kept as vault skills (their hooks and doctor's Plugins section), `statusline.go` the status line install that writes Claude's `statusLine`, `vaultsync.go` its join and sync with the optional `[vault] home` git repository,
  `permissions.go` syncs each home's permission rules through the vault's `permissions/` files and merges the ones two machines changed at once,
  `compat.go` is the compatibility table every command checks and `kennel harness compat`,
  `build.go` is `kennel build`, which writes each `[builds]` file from its vault recipe,
  `harness.go` is `kennel harness show`, which reads what Claude, Codex or pi gets in one scope,
  `recent.go` is `kennel harness recent`, the project picker's folders,
  `mcp.go` is `kennel mcp`, the stdio MCP server serving `app/harness.html` (marked and DOMPurify inlined from
  `app/marked.umd.js` and `app/purify.min.js`) and running every app action as a kennel command on a path a harness show or vault ls listed,
  `file.go` is `kennel vault file log` and `file show` and the one git runner `runGit`,
  `context.go` is `[contexts]`, `kennel context` and the session-start hook `kennel hook context`, `contextrex.go` is `kennel context rex-place`,
  `profileenv.go` holds `[env.<profile>]`, the variables `kennel env` exports from a dotenv file and `kennel route` lists by name,
  `main.go` holds the commands, `kennel doctor` and the zsh hook.
- `route`, `route --clear` and `route --all` print one line per tool (`perTool`); `env` prints none.
- `kennel env` runs on every `cd` in every shell. Keep it to one config read, one routes
  read and one `git rev-parse`.
- `kennel doctor` checks and writes nothing; its Codex trust check starts `codex app-server` only in a home Codex has already run in, since app-server makes its state files in a fresh one; `doctor --fix` (profile links, share links, setup files, builds, permission rules) never moves or deletes a file; it reports and exits 1.
  `kennel build` writes only the files `[builds]` names, moves a file there it did not write, or that was edited since, to the Trash. `vault add` moves the
  original to the Trash and links the vault copy in its place; `vault install` does the same
  only for an original whose files equal the item's last commit.
  `vault update` replaces a copy's files only when they match the vault commit it records.
  `vault unlink` removes only a link into the vault, after the item's files are written beside it.
  `vault venv --build` and `vault rm` delete or replace only a venv holding kennel's `.kennel-requirements` stamp.
- Only items linked on purpose sync: `vault install` links one item at a time, and kennel never
  links a whole harness folder or touches an entry in one that is not a link into the vault, except a `[builds]` file and
  the permission rules `permissions.go` edits in `settings.json`, `config.toml` and `rules/default.rules`.
- The vault's git calls always pass `--git-dir` and `--work-tree`; the vault has no `.git`;
  its only remote is the optional `[vault] home`, which `vaultsync.go` alone talks to.
- Tests run against a throwaway `HOME` and `KENNEL_CONFIG_DIR`, never the real config.
- Verify with the `project-verify` skill; `just test` is the build check.
- `just install` (`tools/deploy.sh`) deploys to every machine in `.env`'s `KENNEL_HOSTS`;
  `.env` and `CLAUDE.local.md` are untracked and hold every host name and account.
