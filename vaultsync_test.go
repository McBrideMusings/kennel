package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// syncWorld is one HOME and config naming a bare home repository, with each
// machine's vault in its own data directory.
type syncWorld struct {
	t    *testing.T
	h    string
	bare string
}

func newSyncWorld(t *testing.T) *syncWorld {
	t.Helper()
	h := vaultSandbox(t)
	w := &syncWorld{t: t, h: h, bare: filepath.Join(h, "home.git")}
	w.gitIn("", "init", "-q", "--bare", "-b", "main", w.bare)
	w.setHome(w.bare)
	starts := 0
	old := startSync
	startSync = func() { starts++ }
	t.Cleanup(func() { startSync = old })
	return w
}

func (w *syncWorld) setHome(url string) {
	w.t.Helper()
	os.MkdirAll(filepath.Join(w.h, ".cfg"), 0o755)
	if err := os.WriteFile(filepath.Join(w.h, ".cfg", "config.toml"), []byte("[vault]\nhome = \""+url+"\"\n"), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// on switches the process to machine m.
func (w *syncWorld) on(m string) { w.t.Setenv("XDG_DATA_HOME", filepath.Join(w.h, "data-"+m)) }

func (w *syncWorld) vdir(m string) string { return filepath.Join(w.h, "data-"+m, "kennel", "vault") }

func (w *syncWorld) write(m, rel, body string, mode os.FileMode) {
	w.t.Helper()
	p := filepath.Join(w.vdir(m), rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		w.t.Fatal(err)
	}
}

func (w *syncWorld) read(m, rel string) string {
	b, _ := os.ReadFile(filepath.Join(w.vdir(m), rel))
	return string(b)
}

func (w *syncWorld) sync(m string) {
	w.t.Helper()
	w.on(m)
	if out, code := vaultRun(w.t, "sync"); code != 0 {
		w.t.Fatalf("vault sync on %s exited %d: %s", m, code, out)
	}
}

func (w *syncWorld) gitIn(dir string, args ...string) string {
	w.t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.hooksPath=/dev/null"}, args...)...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func (w *syncWorld) homeFiles() string { return w.gitIn("", "--git-dir="+w.bare, "ls-tree", "-r", "--name-only", "main") }

func syscallFlockEx(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

func hostShort() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	return h
}

// An edit on one machine reaches another; an unreachable home keeps local
// commits (a sync before another command carries on, `vault sync` fails),
// status counts them without the network, and they land once home is back.
func TestVaultSyncPropagatesAndSurvivesOffline(t *testing.T) {
	w := newSyncWorld(t)
	w.sync("a")
	w.write("a", "skills/x/SKILL.md", "one\n", 0o644)
	w.sync("a")
	w.sync("b")
	if got := w.read("b", "skills/x/SKILL.md"); got != "one\n" {
		t.Fatalf("b reads %q after sync", got)
	}

	w.setHome(filepath.Join(w.h, "missing.git"))
	w.on("a")
	w.write("a", "skills/x/SKILL.md", "one\ntwo\n", 0o644)
	if out, code := vaultRun(t, "ls"); code != 0 {
		t.Fatalf("vault ls with home unreachable exited %d: %s", code, out)
	}
	if _, code := vaultRun(t, "sync"); code != 1 {
		t.Fatalf("explicit sync with home unreachable exited %d, want 1", code)
	}
	w.write("a", "skills/x/SKILL.md", "one\ntwo\nthree\n", 0o644)
	if out, code := vaultRun(t, "status"); code != 0 || !strings.Contains(out, "2 ahead, 0 behind") {
		t.Fatalf("status text offline = %d %q, want 2 ahead", code, out)
	}
	out, code := vaultRun(t, "status", "--json")
	var st struct {
		Synced bool `json:"synced"`
		Ahead  int  `json:"ahead"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil || !st.Synced || st.Ahead != 2 {
		t.Fatalf("status offline = %d %s, want synced with 2 ahead", code, out)
	}

	w.setHome(w.bare)
	w.sync("a")
	w.sync("b")
	if got := w.read("b", "skills/x/SKILL.md"); got != "one\ntwo\nthree\n" {
		t.Fatalf("b reads %q after home came back", got)
	}
	w.on("a")
	if out, _ := vaultRun(t, "status", "--json"); !strings.Contains(out, `"ahead": 0`) {
		t.Fatalf("status after a push = %s, want 0 ahead", out)
	}
}

// Changes to different files of one skill, and to different lines of one
// file, merge with no conflict copy.
func TestVaultSyncMergesSeparateChanges(t *testing.T) {
	w := newSyncWorld(t)
	w.sync("a")
	w.write("a", "skills/x/SKILL.md", "title\nbody\nend\n", 0o644)
	w.write("a", "skills/x/run.sh", "echo\n", 0o755)
	w.sync("a")
	w.sync("b")

	w.write("a", "skills/x/SKILL.md", "title A\nbody\nend\n", 0o644)
	w.write("b", "skills/x/SKILL.md", "title\nbody\nend B\n", 0o644)
	w.write("b", "skills/x/run.sh", "echo b\n", 0o755)
	w.sync("a")
	w.sync("b")
	w.sync("a")
	for _, m := range []string{"a", "b"} {
		if got := w.read(m, "skills/x/SKILL.md"); got != "title A\nbody\nend B\n" {
			t.Fatalf("%s SKILL.md = %q", m, got)
		}
		if got := w.read(m, "skills/x/run.sh"); got != "echo b\n" {
			t.Fatalf("%s run.sh = %q", m, got)
		}
		if _, err := os.Stat(filepath.Join(w.vdir(m), conflictsDir)); err == nil {
			t.Fatalf("%s made a conflict copy for separate changes", m)
		}
	}
}

// The same line changed on both: home's version stays in place, the losing
// side goes to .conflicts/<host>/ (a second conflict gets .1), home never
// holds .conflicts, and status lists the copies.
func TestVaultSyncConflictKeepsBoth(t *testing.T) {
	w := newSyncWorld(t)
	w.sync("a")
	w.write("a", "skills/x/SKILL.md", "base\n", 0o644)
	w.sync("a")
	w.sync("b")

	copyRel := filepath.Join(conflictsDir, hostShort(), "skills/x/SKILL.md")
	for i, pair := range [][2]string{{"A1\n", "B1\n"}, {"A2\n", "B2\n"}} {
		w.write("a", "skills/x/SKILL.md", pair[0], 0o644)
		w.write("b", "skills/x/SKILL.md", pair[1], 0o644)
		w.sync("a")
		w.sync("b")
		if got := w.read("b", "skills/x/SKILL.md"); got != pair[0] {
			t.Fatalf("round %d: b keeps %q in place, want home's %q", i, got, pair[0])
		}
		rel := copyRel
		if i == 1 {
			rel += ".1"
		}
		if got := w.read("b", rel); got != pair[1] {
			t.Fatalf("round %d: %s holds %q, want b's %q", i, rel, got, pair[1])
		}
	}
	if w.read("b", copyRel) != "B1\n" {
		t.Fatal("the second conflict replaced the first copy")
	}
	if strings.Contains(w.homeFiles(), conflictsDir) {
		t.Fatalf("home holds conflict copies:\n%s", w.homeFiles())
	}
	w.sync("a")
	if w.read("a", "skills/x/SKILL.md") != w.read("b", "skills/x/SKILL.md") {
		t.Fatal("a and b did not converge")
	}
	w.on("b")
	if out, _ := vaultRun(t, "status"); !strings.Contains(out, "conflict copy "+copyRel+".1") {
		t.Fatalf("status does not list the copies:\n%s", out)
	}
}

// A skill deleted on one machine and edited on the other comes back with
// the edit, whichever side merges.
func TestVaultSyncEditBeatsDelete(t *testing.T) {
	w := newSyncWorld(t)
	w.sync("a")
	w.write("a", "skills/x/SKILL.md", "base\n", 0o644)
	w.write("a", "skills/y/SKILL.md", "base\n", 0o644)
	w.sync("a")
	w.sync("b")

	os.RemoveAll(filepath.Join(w.vdir("a"), "skills/x"))
	w.write("b", "skills/x/SKILL.md", "edited on b\n", 0o644)
	w.write("a", "skills/y/SKILL.md", "edited on a\n", 0o644)
	os.RemoveAll(filepath.Join(w.vdir("b"), "skills/y"))
	w.sync("a")
	w.sync("b")
	w.sync("a")
	for _, m := range []string{"a", "b"} {
		if got := w.read(m, "skills/x/SKILL.md"); got != "edited on b\n" {
			t.Fatalf("%s skills/x = %q, want b's edit", m, got)
		}
		if got := w.read(m, "skills/y/SKILL.md"); got != "edited on a\n" {
			t.Fatalf("%s skills/y = %q, want a's edit", m, got)
		}
	}
}

// Another machine pushes between this one's fetch and push: the push is
// rejected, the retry merges and lands both.
func TestVaultSyncRetriesRejectedPush(t *testing.T) {
	w := newSyncWorld(t)
	w.sync("a")
	w.write("a", "skills/x/SKILL.md", "a\n", 0o644)
	rival := filepath.Join(w.h, "rival")
	old := beforePush
	t.Cleanup(func() { beforePush = old })
	fired := false
	beforePush = func() {
		if fired {
			return
		}
		fired = true
		w.gitIn("", "clone", "-q", w.bare, rival)
		os.MkdirAll(filepath.Join(rival, "skills/r"), 0o755)
		os.WriteFile(filepath.Join(rival, "skills/r/SKILL.md"), []byte("rival\n"), 0o644)
		w.gitIn(rival, "add", "-A")
		w.gitIn(rival, "commit", "-qm", "rival")
		w.gitIn(rival, "push", "-q", "origin", "HEAD:main")
	}
	w.sync("a")
	if !fired {
		t.Fatal("the rival push never ran")
	}
	files := w.homeFiles()
	if !strings.Contains(files, "skills/x/SKILL.md") || !strings.Contains(files, "skills/r/SKILL.md") {
		t.Fatalf("home after the retry holds:\n%s", files)
	}
}

// A hook script keeps its executable bit across machines and resolves by its
// bare name.
func TestVaultSyncHookExecutable(t *testing.T) {
	w := newSyncWorld(t)
	w.sync("a")
	w.write("a", "hooks/guard.sh", "#!/bin/sh\n", 0o755)
	w.sync("a")
	w.sync("b")
	fi, err := os.Stat(filepath.Join(w.vdir("b"), "hooks/guard.sh"))
	if err != nil || fi.Mode()&0o111 == 0 {
		t.Fatalf("b's hooks/guard.sh: %v, mode %v", err, fi)
	}
	w.on("b")
	if out, code := vaultRun(t, "log", "guard.sh"); code != 0 || !strings.Contains(out, "hooks/guard.sh") {
		t.Fatalf("vault log guard.sh = %d %q", code, out)
	}
}

// A vault with files made before [vault] home was set shares no history with
// home: sync refuses and changes nothing.
func TestVaultSyncRefusesUnrelatedHistory(t *testing.T) {
	w := newSyncWorld(t)
	w.sync("a")
	w.write("a", "skills/x/SKILL.md", "a\n", 0o644)
	w.sync("a")

	os.WriteFile(filepath.Join(w.h, ".cfg", "config.toml"), nil, 0o644)
	w.on("b")
	w.write("b", "skills/mine/SKILL.md", "mine\n", 0o644)
	if _, code := vaultRun(t, "ls"); code != 0 {
		t.Fatal("local-only vault ls failed")
	}
	w.setHome(w.bare)
	vaultB := "--git-dir=" + filepath.Join(w.h, "data-b", "kennel", "vault.git")
	headB, homeMain := w.gitIn("", vaultB, "rev-parse", "HEAD"), w.gitIn("", "--git-dir="+w.bare, "rev-parse", "main")
	out, code := vaultRun(t, "sync")
	if code != 1 {
		t.Fatalf("sync of an unrelated vault exited %d: %s", code, out)
	}
	if w.read("b", "skills/mine/SKILL.md") != "mine\n" || strings.Contains(w.homeFiles(), "skills/mine") {
		t.Fatal("the refused sync changed something")
	}
	if w.gitIn("", vaultB, "rev-parse", "HEAD") != headB || w.gitIn("", "--git-dir="+w.bare, "rev-parse", "main") != homeMain {
		t.Fatal("the refused sync moved the vault's HEAD or home's main")
	}
}

// Status before any sync: a vault with no home says it never syncs; one whose
// home was never reached counts its local commits.
func TestVaultStatusText(t *testing.T) {
	w := newSyncWorld(t)
	os.WriteFile(filepath.Join(w.h, ".cfg", "config.toml"), nil, 0o644)
	w.on("a")
	if out, _ := vaultRun(t, "status"); !strings.Contains(out, "no [vault] home: this vault never syncs") {
		t.Fatalf("status with no home = %q", out)
	}
	w.setHome(filepath.Join(w.h, "missing.git"))
	w.on("b")
	if _, code := vaultRun(t, "status"); code == 0 {
		t.Fatal("a new vault was created while its home was unreachable")
	}
}

// Two background syncers: the second finds the sync lock taken and leaves
// the pending mark; the holder, or the next syncer, picks it up.
func TestVaultSyncCoalescesBackgroundSyncs(t *testing.T) {
	w := newSyncWorld(t)
	w.sync("a")
	w.write("a", "skills/x/SKILL.md", "a\n", 0o644)
	w.on("a")
	lock, err := os.OpenFile(syncLockPath(), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscallFlockEx(lock); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(syncPendingPath(), nil, 0o644)
	if _, code := vaultRun(t, "sync", "--coalesce"); code != 0 {
		t.Fatal("a second syncer failed instead of leaving")
	}
	if _, err := os.Stat(syncPendingPath()); err != nil {
		t.Fatal("the second syncer cleared a mark it did not act on")
	}
	if strings.Contains(w.homeFiles(), "skills/x") {
		t.Fatal("the second syncer pushed while another held the lock")
	}
	lock.Close()
	if _, code := vaultRun(t, "sync", "--coalesce"); code != 0 {
		t.Fatal("the syncer failed once the lock was free")
	}
	if _, err := os.Stat(syncPendingPath()); err == nil || !strings.Contains(w.homeFiles(), "skills/x/SKILL.md") {
		t.Fatal("the pending sync never ran")
	}
}

// An edit committed through `vault commit` asks for a background sync only
// when the vault has a home; the background syncer clears the pending mark
// and pushes.
func TestVaultCommitStartsBackgroundSync(t *testing.T) {
	w := newSyncWorld(t)
	starts := 0
	startSync = func() { starts++ }
	w.sync("a")
	w.write("a", "skills/x/SKILL.md", "a\n", 0o644)
	w.on("a")
	if _, code := vaultRun(t, "commit", "--session", "s", "--harness", "claude", filepath.Join(w.vdir("a"), "skills/x/SKILL.md")); code != 0 {
		t.Fatal("vault commit failed")
	}
	if starts != 1 {
		t.Fatalf("background sync started %d times, want 1", starts)
	}
	os.WriteFile(syncPendingPath(), nil, 0o644)
	if _, code := vaultRun(t, "sync", "--coalesce"); code != 0 {
		t.Fatal("vault sync --coalesce failed")
	}
	if _, err := os.Stat(syncPendingPath()); err == nil {
		t.Fatal("the pending mark survived the background sync")
	}
	if !strings.Contains(w.homeFiles(), "skills/x/SKILL.md") {
		t.Fatal("the background sync did not push")
	}

	os.Remove(filepath.Join(w.h, ".cfg", "config.toml"))
	w.write("a", "skills/x/SKILL.md", "b\n", 0o644)
	vaultRun(t, "commit", "--session", "s", "--harness", "claude", filepath.Join(w.vdir("a"), "skills/x/SKILL.md"))
	if starts != 1 {
		t.Fatalf("a vault with no home started a background sync")
	}
}
