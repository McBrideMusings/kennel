package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeUV puts a uv on PATH that logs each call to the returned file, makes
// <dir>/bin/python for `uv venv <dir>`, and fails `uv pip sync` on a
// requirements file holding FAIL.
func fakeUV(t *testing.T, h string) string {
	t.Helper()
	bin := filepath.Join(h, "fakebin")
	os.MkdirAll(bin, 0o755)
	log := filepath.Join(h, "uv.log")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
if [ "$1" = venv ]; then
  for a in "$@"; do dir="$a"; done
  mkdir -p "$dir/bin" && : > "$dir/bin/python"
fi
if [ "$1" = pip ]; then
  for a in "$@"; do req="$a"; done
  if grep -q FAIL "$req"; then echo "error: no package FAIL" >&2; exit 1; fi
fi
`
	os.WriteFile(filepath.Join(bin, "uv"), []byte(script), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return log
}

func uvCalls(t *testing.T, log string) int {
	t.Helper()
	b, _ := os.ReadFile(log)
	return strings.Count(string(b), "\n")
}

// vaultWithVenvSkill is vaultWithSkill's sandbox whose skill declares
// requirements.txt, with startVenvBuild counting its calls instead of
// starting a process.
func vaultWithVenvSkill(t *testing.T, reqs string) (h, item string, starts *int) {
	t.Helper()
	h = vaultSandbox(t)
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(vaultConfig), 0o644)
	src := filepath.Join(h, "src", "recomp")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("v1\n"), 0o644)
	os.WriteFile(filepath.Join(src, venvRequirements), []byte(reqs), 0o644)
	n := 0
	old := startVenvBuild
	startVenvBuild = func() { n++ }
	t.Cleanup(func() { startVenvBuild = old })
	if out, code := vaultRun(t, "add", src); code != 0 {
		t.Fatalf("vault add exited %d: %s", code, out)
	}
	return h, filepath.Join(h, ".local", "share", "kennel", "vault", "skills", "recomp"), &n
}

// vaultErr runs a vault command and returns what it wrote to stderr.
func vaultErr(t *testing.T, args ...string) (string, int) {
	t.Helper()
	return capture(t, &os.Stderr, func() int { return run(append([]string{"vault"}, args...)) })
}

func stampOf(t *testing.T, h string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h, ".local", "share", "kennel", "venvs", "recomp", venvStamp))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// install builds the venv once; a second install builds nothing; a changed
// requirements.txt reads stale, a vault command starts a background build,
// and --build rebuilds it; ls --json reports the state.
func TestVaultVenvInstallAndRebuild(t *testing.T) {
	log := fakeUV(t, t.TempDir())
	h, item, starts := vaultWithVenvSkill(t, "six==1.16.0\n")
	if out, code := vaultRun(t, "install", "recomp", "claude"); code != 0 || !strings.Contains(out, "venv:") {
		t.Fatalf("install exited %d: %s", code, out)
	}
	if got, want := stampOf(t, h), requirementsHash([]byte("six==1.16.0\n")); got != want {
		t.Fatalf("stamp %q, want %q", got, want)
	}
	if c := uvCalls(t, log); c != 2 {
		t.Fatalf("uv ran %d times for one build, want 2 (venv, pip sync)", c)
	}
	if out, code := vaultRun(t, "install", "recomp", "claude"); code != 0 || !strings.Contains(out, "(current)") {
		t.Fatalf("second install exited %d: %s", code, out)
	}
	if c := uvCalls(t, log); c != 2 {
		t.Fatalf("a current venv was rebuilt: uv ran %d times", c)
	}
	if *starts != 0 {
		t.Fatalf("a current venv started %d background builds", *starts)
	}

	os.WriteFile(filepath.Join(item, venvRequirements), []byte("six==1.17.0\n"), 0o644)
	out, _ := vaultRun(t, "ls", "--json")
	var l vaultList
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatalf("ls --json: %v\n%s", err, out)
	}
	if len(l.Skills) != 1 || l.Skills[0].Venv == nil || l.Skills[0].Venv.State != "stale" {
		t.Fatalf("ls --json venv = %+v, want stale", l.Skills)
	}
	if *starts != 1 {
		t.Fatalf("a stale venv started %d background builds, want 1", *starts)
	}
	if out, code := vaultRun(t, "venv", "--build"); code != 0 {
		t.Fatalf("venv --build exited %d: %s", code, out)
	}
	if got, want := stampOf(t, h), requirementsHash([]byte("six==1.17.0\n")); got != want {
		t.Fatalf("after rebuild stamp %q, want %q", got, want)
	}
	if out, _ := vaultRun(t, "venv", "recomp"); !strings.HasSuffix(strings.TrimSpace(out), "current") {
		t.Fatalf("venv recomp = %q, want current", out)
	}
}

// A failed rebuild leaves the working venv and no half-built one.
func TestVaultVenvFailedBuildKeepsOld(t *testing.T) {
	fakeUV(t, t.TempDir())
	h, item, starts := vaultWithVenvSkill(t, "six==1.16.0\n")
	if out, code := vaultRun(t, "install", "recomp", "claude"); code != 0 {
		t.Fatalf("install exited %d: %s", code, out)
	}
	good := stampOf(t, h)
	os.WriteFile(filepath.Join(item, venvRequirements), []byte("FAIL\n"), 0o644)
	out, code := vaultErr(t, "venv", "--build")
	if code == 0 || !strings.Contains(out, "no package FAIL") {
		t.Fatalf("failing build exited %d: %s", code, out)
	}
	if got := stampOf(t, h); got != good {
		t.Fatalf("the old venv's stamp became %q", got)
	}
	if _, err := os.Stat(filepath.Join(h, ".local", "share", "kennel", "venvs", ".recomp.new")); err == nil {
		t.Fatal("a half-built venv was left behind")
	}
	if out, _ := vaultRun(t, "venv", "recomp"); !strings.HasSuffix(strings.TrimSpace(out), "failed") {
		t.Fatalf("venv recomp = %q, want failed", out)
	}
	// A failed build waits for a change to requirements.txt; other commands start no retry.
	*starts = 0
	vaultRun(t, "ls")
	if *starts != 0 {
		t.Fatalf("a failed venv started %d background builds", *starts)
	}
	os.WriteFile(filepath.Join(item, venvRequirements), []byte("six==1.17.0\n"), 0o644)
	vaultRun(t, "ls")
	if *starts != 1 {
		t.Fatalf("changed requirements after a failure started %d builds, want 1", *starts)
	}
}

// A folder kennel did not build stays where it is: no build, no delete.
func TestVaultVenvUnmanagedKept(t *testing.T) {
	fakeUV(t, t.TempDir())
	h, _, starts := vaultWithVenvSkill(t, "six==1.16.0\n")
	mine := filepath.Join(h, ".local", "share", "kennel", "venvs", "recomp")
	os.MkdirAll(filepath.Join(mine, "bin"), 0o755)
	os.WriteFile(filepath.Join(mine, "bin", "python"), nil, 0o755)
	os.WriteFile(filepath.Join(mine, "keep"), []byte("mine\n"), 0o644)
	out, code := vaultErr(t, "install", "recomp", "claude")
	if code == 0 || !strings.Contains(out, "kennel did not build it") {
		t.Fatalf("install over an unmanaged venv exited %d: %s", code, out)
	}
	if *starts != 0 {
		t.Fatalf("an unmanaged venv started %d background builds", *starts)
	}
	if out, code := vaultErr(t, "venv", "--build"); code == 0 || !strings.Contains(out, "leaves it alone") {
		t.Fatalf("venv --build over an unmanaged venv exited %d: %s", code, out)
	}
	if b, err := os.ReadFile(filepath.Join(mine, "keep")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the unmanaged venv was changed: %q %v", b, err)
	}
	vaultRun(t, "rm", "recomp") // refused while linked; unlink first
	os.Remove(filepath.Join(h, ".claude", "skills", "recomp"))
	os.Remove(filepath.Join(h, "src", "recomp"))
	if out, code := vaultRun(t, "rm", "recomp"); code != 0 {
		t.Fatalf("rm exited %d: %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(mine, "keep")); err != nil {
		t.Fatal("rm deleted a venv kennel did not build")
	}
}

// A skill no live link reaches gets no venv, and rm removes the venv kennel built.
func TestVaultVenvUnlinkedAndRm(t *testing.T) {
	log := fakeUV(t, t.TempDir())
	h, _, _ := vaultWithVenvSkill(t, "six==1.16.0\n")
	if out, code := vaultRun(t, "install", "recomp", "claude"); code != 0 {
		t.Fatalf("install exited %d: %s", code, out)
	}
	os.Remove(filepath.Join(h, ".claude", "skills", "recomp"))
	os.Remove(filepath.Join(h, "src", "recomp"))
	os.WriteFile(filepath.Join(h, ".local", "share", "kennel", "vault", "skills", "recomp", venvRequirements), []byte("six==1.17.0\n"), 0o644)
	before := uvCalls(t, log)
	if out, code := vaultRun(t, "venv", "--build"); code != 0 {
		t.Fatalf("venv --build exited %d: %s", code, out)
	}
	if c := uvCalls(t, log); c != before {
		t.Fatalf("an unlinked skill's venv was built: uv ran %d more times", c-before)
	}
	if out, code := vaultRun(t, "rm", "recomp"); code != 0 {
		t.Fatalf("rm exited %d: %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(h, ".local", "share", "kennel", "venvs", "recomp")); err == nil {
		t.Fatal("rm left the skill's venv")
	}
	if _, err := os.Stat(filepath.Join(h, ".local", "share", "kennel", "venvs", ".recomp.lock")); err == nil {
		t.Fatal("rm left the skill's lock file")
	}
}

// Without uv, install keeps the link and says what is missing.
func TestVaultVenvNoUV(t *testing.T) {
	h, _, _ := vaultWithVenvSkill(t, "six==1.16.0\n")
	git, _ := exec.LookPath("git")
	t.Setenv("PATH", filepath.Dir(git))
	out, code := vaultErr(t, "install", "recomp", "claude")
	if code == 0 || !strings.Contains(out, "uv is not on PATH") {
		t.Fatalf("install without uv exited %d: %s", code, out)
	}
	if _, err := os.Readlink(filepath.Join(h, ".claude", "skills", "recomp")); err != nil {
		t.Fatalf("the link did not stand: %v", err)
	}
}
