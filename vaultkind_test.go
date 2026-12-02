package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vault add --kind files one script under statuslines/ or hooks/, links it
// back, and the bare name resolves for log; vault ls lists status lines; an
// edit through the link is committed by the edit hook.
func TestVaultAddKind(t *testing.T) {
	h := vaultSandbox(t)
	t.Setenv("KENNEL_HARNESS", "")
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(vaultConfig), 0o644)
	script := filepath.Join(h, ".claude", "statusline-command.sh")
	os.MkdirAll(filepath.Dir(script), 0o755)
	os.WriteFile(script, []byte("#!/bin/bash\necho a\n"), 0o755)
	if out, code := vaultRun(t, "add", script, "--kind", "statusline"); code != 0 {
		t.Fatalf("add --kind statusline exited %d: %s", code, out)
	}
	item := filepath.Join(h, ".local", "share", "kennel", "vault", "statuslines", "statusline-command.sh")
	if got, _ := os.Readlink(script); got != item {
		t.Fatalf("%s links to %q, want %s", script, got, item)
	}
	if fi, err := os.Stat(item); err != nil || fi.Mode()&0o111 == 0 {
		t.Fatalf("vault copy: %v, mode %v", err, fi)
	}
	if lines := vaultLogLines(t, "statusline-command.sh"); len(lines) != 1 || !strings.Contains(lines[0], "add statuslines/statusline-command.sh") {
		t.Fatalf("log by bare name: %q", lines)
	}

	guard := filepath.Join(h, ".claude", "hooks", "guard.sh")
	os.MkdirAll(filepath.Dir(guard), 0o755)
	os.WriteFile(guard, []byte("#!/bin/sh\n"), 0o755)
	if out, code := vaultRun(t, "add", guard, "--kind", "hook"); code != 0 {
		t.Fatalf("add --kind hook exited %d: %s", code, out)
	}
	if got, _ := os.Readlink(guard); !strings.HasSuffix(got, filepath.Join("vault", "hooks", "guard.sh")) {
		t.Fatalf("%s links to %q", guard, got)
	}

	js, code := vaultRun(t, "ls", "--json")
	var l vaultList
	if code != 0 || json.Unmarshal([]byte(js), &l) != nil || len(l.Statuslines) != 1 || l.Statuslines[0].Item != "statuslines/statusline-command.sh" {
		t.Fatalf("ls --json: exit %d, %s", code, js)
	}
	if out, _ := vaultRun(t, "ls"); !strings.Contains(out, "statuslines/statusline-command.sh  linked:\n    ~/.claude/statusline-command.sh  (claude)\n") {
		t.Fatalf("ls text lacks the status line:\n%s", out)
	}

	os.WriteFile(script, []byte("#!/bin/bash\necho b\n"), 0o755)
	if code := feedVaultHook(t, editPayload("s1", script)); code != 0 {
		t.Fatalf("vault hook exited %d", code)
	}
	if lines := vaultLogLines(t, "statusline-command.sh"); len(lines) != 2 || !strings.Contains(lines[0], "s1") {
		t.Fatalf("after an edit: %q", lines)
	}
}

func TestVaultAddKindRefuses(t *testing.T) {
	h := vaultSandbox(t)
	dir := filepath.Join(h, "src", "tool")
	os.MkdirAll(dir, 0o755)
	script := filepath.Join(h, "src", "s.sh")
	os.WriteFile(script, []byte("x\n"), 0o644)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"add", dir, "--kind", "statusline"}, "is not a file"},
		{[]string{"add", script, "--kind", "skill"}, `unknown --kind "skill"`},
		{[]string{"add", script}, "--kind statusline|hook"},
		{[]string{"add", script, "--kind"}, "usage: kennel vault add"},
	} {
		out, code := capture(t, &os.Stderr, func() int { return run(append([]string{"vault"}, c.args...)) })
		if code != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%v: exit %d, %q; want 1 with %q", c.args, code, out, c.want)
		}
	}
	if fi, err := os.Lstat(script); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("a refused add touched %s", script)
	}
}

// Two vaults created in the same second get different root commits, so sync
// never takes unrelated vaults for one history.
func TestVaultRootCommitsDiffer(t *testing.T) {
	var roots []string
	for range 2 {
		h := vaultSandbox(t)
		if _, code := vaultRun(t, "ls"); code != 0 {
			os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
			os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(vaultConfig), 0o644)
			vaultRun(t, "ls")
		}
		root, err := vaultAt().git("rev-list", "--max-parents=0", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, strings.TrimSpace(root))
	}
	if roots[0] == "" || roots[0] == roots[1] {
		t.Fatalf("root commits %q", roots)
	}
}
