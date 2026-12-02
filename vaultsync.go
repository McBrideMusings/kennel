package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
)

const (
	homeRef      = "refs/remotes/home/main" // home's main as of the last fetch
	conflictsDir = ".conflicts"             // this machine's losing sides, never committed
)

// netArgs bound every call that reaches home: ssh gives up connecting after
// 5s (it still reads ~/.ssh/config), and https after 10s under 1 KB/s.
var netArgs = []string{
	"-c", "core.sshCommand=ssh -o ConnectTimeout=5 -o BatchMode=yes",
	"-c", "http.lowSpeedLimit=1000", "-c", "http.lowSpeedTime=10",
}

// beforePush runs just before each push; tests use it to land a rival push.
var beforePush = func() {}

// vaultRemote reads [vault] home and nothing else from config.toml, so a
// mistake elsewhere in the file never stops the vault. No file, or no key,
// means a vault that never syncs.
func vaultRemote() (string, error) {
	var raw struct {
		Vault rawVault `toml:"vault"`
	}
	if _, err := toml.DecodeFile(configPath(), &raw); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("%s: %v", configPath(), err)
	}
	h := strings.TrimSpace(raw.Vault.Home)
	if strings.HasPrefix(h, "~/") || strings.HasPrefix(h, "/") {
		h = expand(h)
	}
	return h, nil
}

// fetch copies home's branches under refs/remotes/home/. An empty home
// fetches nothing and succeeds.
func (v *vault) fetch() error {
	_, err := v.gitWith(netArgs, "fetch", "-q", "--no-tags", "--prune", v.remote, "+refs/heads/*:refs/remotes/home/*")
	return err
}

func (v *vault) hasRef(ref string) bool {
	_, err := v.git("rev-parse", "-q", "--verify", ref)
	return err == nil
}

func (v *vault) count(revs string) int {
	out, err := v.git("rev-list", "--count", revs)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

// sync commits local changes, merges home's main and pushes the result. The
// vault lock is dropped while git talks to home, so edits keep committing.
// An unreachable home keeps every local commit; explicit (`vault sync`)
// reports that as a failure, a sync before another command does not.
func (v *vault) sync(explicit bool) error {
	if err := v.sweep(); err != nil {
		return err
	}
	if v.remote == "" {
		return nil
	}
	before := v.topItems("HEAD")
	defer v.warnRemoved(before)
	// hack: three tries cover two machines racing; raise it if more machines push at once.
	for try := 1; try <= 3; try++ {
		unlockVault()
		err := v.fetch()
		lockVault()
		if err != nil {
			logf("vault sync: home %s unreachable: %v", v.remote, err)
			if explicit {
				return fmt.Errorf("home %s unreachable, local commits kept: %v", v.remote, err)
			}
			fmt.Fprintf(os.Stderr, "kennel: vault home unreachable, local commits kept\n")
			return nil
		}
		before := v.count("HEAD")
		if err := v.mergeHome(); err != nil {
			return err
		}
		pulled := v.count("HEAD") - before
		if v.hasRef(homeRef) && v.count(homeRef+"..HEAD") == 0 {
			v.report(explicit, pulled, 0)
			return nil
		}
		ahead := v.count("HEAD")
		if v.hasRef(homeRef) {
			ahead = v.count(homeRef + "..HEAD")
		}
		beforePush()
		unlockVault()
		_, err = v.gitWith(netArgs, "push", "-q", v.remote, "HEAD:refs/heads/main")
		lockVault()
		if err == nil {
			if _, err := v.git("update-ref", homeRef, "HEAD"); err != nil {
				return err
			}
			v.report(explicit, pulled, ahead)
			return nil
		}
		logf("vault sync: push %d to %s rejected: %v", try, v.remote, err)
	}
	return fmt.Errorf("push to home %s rejected 3 times; run `kennel vault sync` again", v.remote)
}

// topItems lists the items the vault holds at rev: skills/<name>,
// snippets/<name>.md, hooks/<name> and statuslines/<name>.
func (v *vault) topItems(rev string) map[string]bool {
	items := map[string]bool{}
	args := []string{"ls-tree", "--name-only", rev, "--"}
	for _, k := range itemKinds {
		args = append(args, k+"/")
	}
	out, err := v.git(args...)
	if err != nil {
		return items
	}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l != "" {
			items[l] = true
		}
	}
	return items
}

// warnRemoved prints each link on this machine to an item the vault held
// before this sync and no longer holds: home removed it.
func (v *vault) warnRemoved(before map[string]bool) {
	after := v.topItems("HEAD")
	gone := map[string]bool{}
	for it := range before {
		if !after[it] {
			gone[it] = true
		}
	}
	if len(gone) == 0 {
		return
	}
	cfg, err := loadConfig()
	if err != nil {
		logf("vault sync: home removed %d items; links to them go unchecked: %v", len(gone), err)
		return
	}
	links, _, err := linkIndex(v, cfg)
	if err != nil {
		logf("vault sync: home removed %d items; links to them go unchecked: %v", len(gone), err)
		return
	}
	for _, l := range links {
		if l.Dangling && gone[l.Item] {
			fmt.Fprintf(os.Stderr, "kennel: %s\n", danglingText(l))
			logf("vault sync: home removed %s; %s links to it", l.Item, l.Path)
		}
	}
}

// danglingText names a link to a removed item and the two ways to fix it.
func danglingText(l vaultLink) string {
	p := tilde(l.Path)
	return fmt.Sprintf("%s links to %s, which the vault no longer holds; `kennel vault unlink %s` keeps a copy, `rm %s` drops the link", p, l.Item, p, p)
}

// vaultState is how the vault stands as of the last sync, read without the
// network: home, commits ahead of and behind it, conflict copies, and links
// on this machine to items the vault no longer holds.
type vaultState struct {
	Home      string      `json:"home"`
	Synced    bool        `json:"synced"`
	Ahead     int         `json:"ahead"`
	Behind    int         `json:"behind"`
	Conflicts []string    `json:"conflicts"`
	Dangling  []vaultLink `json:"dangling"`
}

// state reads vaultState from the vault's git and folders. It commits
// nothing, so edits not yet swept do not count; with no cfg it lists no
// dangling links.
func (v *vault) state(cfg *Config) vaultState {
	st := vaultState{Home: v.remote, Conflicts: []string{}, Dangling: []vaultLink{}}
	if v.remote != "" && v.hasRef(homeRef) {
		st.Synced = true
		st.Ahead, st.Behind = v.count(homeRef+"..HEAD"), v.count("HEAD.."+homeRef)
	} else if v.remote != "" {
		st.Ahead = v.count("HEAD")
	}
	filepath.WalkDir(filepath.Join(v.dir, conflictsDir), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(v.dir, p)
			st.Conflicts = append(st.Conflicts, rel)
		}
		return nil
	})
	if cfg != nil {
		links, _, _ := linkIndex(v, cfg)
		for _, l := range links {
			if l.Dangling {
				st.Dangling = append(st.Dangling, l)
			}
		}
	}
	return st
}

func (v *vault) report(explicit bool, pulled, pushed int) {
	logf("vault sync: %s pulled %d commits, pushed %d", v.remote, pulled, pushed)
	if explicit {
		fmt.Printf("pulled %d commits, pushed %d\n", pulled, pushed)
	}
}

// mergeHome merges home's main into the vault. When both sides changed a
// file, home's version stays and this machine's goes to .conflicts/<host>/;
// when one side deleted a file the other changed, the change stays.
func (v *vault) mergeHome() error {
	if !v.hasRef(homeRef) {
		return nil
	}
	if err := v.sweep(); err != nil {
		return err
	}
	if _, err := v.git("merge-base", "HEAD", homeRef); err != nil {
		files, _ := v.git("ls-tree", "-r", "--name-only", "HEAD")
		if strings.TrimSpace(files) != "" {
			return fmt.Errorf("this vault and home %s share no history: the vault was made before [vault] home was set", v.remote)
		}
		if _, err := v.git("reset", "-q", "--hard", homeRef); err != nil {
			return err
		}
		logf("vault sync: empty vault took home's history from %s", v.remote)
		return nil
	}
	_, merr := v.git("merge", "-q", "--no-edit", "-m", "merge home", homeRef)
	if merr == nil {
		return nil
	}
	stages, err := v.unmerged()
	if err != nil {
		return err
	}
	if len(stages) == 0 {
		v.abortMerge()
		logf("vault sync: merge with home stopped: %v", merr)
		return fmt.Errorf("merge with home stopped: %v", merr)
	}
	for p, st := range stages {
		switch {
		case st[2] && st[3]:
			saved, err := v.saveOurs(p)
			if err != nil {
				v.abortMerge()
				return err
			}
			if _, err := v.git("checkout", "--theirs", "--", p); err != nil {
				v.abortMerge()
				return err
			}
			fmt.Fprintf(os.Stderr, "kennel: conflict in %s: home's version kept, this machine's at %s\n", p, saved)
			logf("vault sync: conflict %s, this machine's version saved to %s", p, saved)
		case st[2]:
			logf("vault sync: %s deleted on home, edited here: edit kept", p)
		case st[3]:
			if _, err := v.git("checkout", "--theirs", "--", p); err != nil {
				v.abortMerge()
				return err
			}
			logf("vault sync: %s deleted here, edited on home: edit kept", p)
		}
		if _, err := v.git("add", "--", p); err != nil {
			v.abortMerge()
			return err
		}
	}
	if left, _ := v.unmerged(); len(left) > 0 {
		v.abortMerge()
		return fmt.Errorf("merge with home left %d paths unresolved; nothing changed", len(left))
	}
	_, err = v.git("commit", "-q", "--no-edit", "-m", "merge home (conflicts kept)")
	return err
}

// unmerged maps each conflicted path to the index stages it has: 1 base,
// 2 this machine, 3 home.
func (v *vault) unmerged() (map[string][4]bool, error) {
	out, err := v.git("ls-files", "-u", "-z")
	if err != nil {
		return nil, err
	}
	m := map[string][4]bool{}
	for _, rec := range strings.Split(out, "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			continue
		}
		n, _ := strconv.Atoi(f[2])
		st := m[path]
		if n >= 1 && n <= 3 {
			st[n] = true
		}
		m[path] = st
	}
	return m, nil
}

func (v *vault) abortMerge() { v.git("merge", "--abort") }

// saveOurs writes this machine's side of a conflicted file under
// .conflicts/<host>/<path>, adding .1, .2 … rather than replacing an
// earlier one, and returns that path relative to the vault.
func (v *vault) saveOurs(p string) (string, error) {
	body, err := v.git("cat-file", "blob", ":2:"+p)
	if err != nil {
		return "", err
	}
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	rel := filepath.Join(conflictsDir, host, p)
	for n := 1; ; n++ {
		if _, err := os.Lstat(filepath.Join(v.dir, rel)); errors.Is(err, os.ErrNotExist) {
			break
		}
		rel = filepath.Join(conflictsDir, host, p) + "." + strconv.Itoa(n)
	}
	dst := filepath.Join(v.dir, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	return rel, os.WriteFile(dst, []byte(body), 0o644)
}

// vaultStatus prints how the vault stands against home as of the last fetch,
// and each conflict copy. It never reaches the network.
func vaultStatus(v *vault, args []string) int {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 1 || (len(args) == 1 && !asJSON) {
		return failf("usage: kennel vault status [--json]")
	}
	if err := v.sweep(); err != nil {
		return failf("%v", err)
	}
	cfg, _ := loadConfig()
	st := v.state(cfg)
	if asJSON {
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	switch {
	case v.remote == "":
		fmt.Println("no [vault] home: this vault never syncs")
	case !st.Synced:
		fmt.Printf("home %s: never synced, %d local commits\n", v.remote, st.Ahead)
	default:
		fmt.Printf("home %s: %d ahead, %d behind as of the last sync\n", v.remote, st.Ahead, st.Behind)
	}
	for _, c := range st.Conflicts {
		fmt.Println("conflict copy " + c)
	}
	for _, l := range st.Dangling {
		fmt.Println("dangling " + danglingText(l))
	}
	return 0
}

func syncLockPath() string    { return filepath.Join(dataDir(), "vault-sync.lock") }
func syncPendingPath() string { return filepath.Join(dataDir(), "vault-sync.pending") }

// startSync asks for a background sync after an edit. It marks a sync
// pending and starts `kennel vault sync --coalesce`, which runs it unless
// another one is already running and will see the mark.
var startSync = func() {
	os.WriteFile(syncPendingPath(), nil, 0o644)
	exe, err := os.Executable()
	if err != nil {
		return
	}
	c := exec.Command(exe, "vault", "sync", "--coalesce")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if c.Start() == nil {
		c.Process.Release()
	}
}

// vaultSyncCoalesced is one background syncer: it holds vault-sync.lock and
// syncs until no sync is pending. A second one finds the lock taken and
// leaves the pending mark for the first.
func vaultSyncCoalesced() int {
	if err := os.MkdirAll(dataDir(), 0o755); err != nil {
		return failf("%v", err)
	}
	for {
		lock, err := os.OpenFile(syncLockPath(), os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return failf("%v", err)
		}
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			lock.Close()
			return 0
		}
		for {
			if err := os.Remove(syncPendingPath()); errors.Is(err, os.ErrNotExist) {
				break
			}
			v, err := openVault()
			if err == nil {
				err = v.sync(false)
				v.afterSync()
			}
			if err != nil {
				logf("vault sync (background): %v", err)
			}
		}
		lock.Close()
		// A mark written after the last check and before the unlock found the
		// lock taken; pick it up rather than leave it waiting for the next edit.
		if _, err := os.Stat(syncPendingPath()); err != nil {
			return 0
		}
	}
}

// homeArg turns join's argument into the [vault] home it writes: a URL or
// host:path as given, a local path made absolute and written from ~.
func homeArg(arg string) (string, error) {
	if strings.Contains(arg, "://") {
		return arg, nil
	}
	if i := strings.Index(arg, ":"); i > 0 && !strings.Contains(arg[:i], "/") {
		return arg, nil
	}
	p, err := filepath.Abs(expand(arg))
	if err != nil {
		return "", err
	}
	return tilde(p), nil
}

// vaultJoin points this machine's vault at home: it writes [vault] home,
// starts the vault from home's history and links nothing. config.toml is
// written only once the vault shares history with home, so a refused join
// leaves it as it was.
func vaultJoin(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return failf("usage: kennel vault join <home>")
	}
	want, err := homeArg(args[0])
	if err != nil {
		return failf("%v", err)
	}
	path := configPath()
	src, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return failf("%v", err)
	}
	cur, err := vaultRemote()
	if err != nil {
		return failf("%v", err)
	}
	if cur != "" && cur != expand(want) {
		return failf("%s already names [vault] home %s; nothing was changed", tilde(path), cur)
	}
	edited, err := setVaultHome(src, want)
	if err != nil {
		return failf("%s: %v", tilde(path), err)
	}
	v, err := openVault()
	if err != nil {
		return failf("%v", err)
	}
	v.remote = expand(want)
	serr := v.sync(true)
	if !v.hasRef(homeRef) {
		return failf("%v; %s unchanged", serr, tilde(path))
	}
	if _, err := v.git("merge-base", "HEAD", homeRef); err != nil {
		return failf("%v; %s unchanged", serr, tilde(path))
	}
	if cur == "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return failf("%v", err)
		}
		if err := writeAtomic(path, edited); err != nil {
			return failf("the vault joined %s, but writing %s failed: %v", want, tilde(path), err)
		}
	}
	logf("vault join: %s home %s, vault %s", path, want, v.dir)
	if serr != nil {
		return failf("joined %s, but %v", want, serr)
	}
	n := 0
	for _, kind := range []string{"skills", "snippets", "hooks", "statuslines"} {
		ents, _ := os.ReadDir(filepath.Join(v.dir, kind))
		for _, e := range ents {
			if !strings.HasPrefix(e.Name(), ".") {
				n++
			}
		}
	}
	fmt.Printf("Joined %s: %d items in %s, none linked\n  link one with: kennel vault install <item> <claude|codex|pi>\n", want, n, tilde(v.dir))
	return 0
}
