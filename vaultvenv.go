package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// A vault skill declares its Python packages in requirements.txt at its top.
// kennel builds a venv for it outside the vault, on every machine that links
// the skill, at venvDir(<skill>), and the skill names that path (`kennel
// vault venv <skill>` prints it).
const (
	venvRequirements = "requirements.txt"
	venvStamp        = ".kennel-requirements" // sha256 of the requirements the venv was built from
)

func venvsDir() string            { return filepath.Join(dataDir(), "venvs") }
func venvDir(skill string) string { return filepath.Join(venvsDir(), skill) }

// venvFailedPath records the last failed build: the requirements hash, then uv's error.
func venvFailedPath(skill string) string { return filepath.Join(venvsDir(), "."+skill+".failed") }
func venvLockPath(skill string) string   { return filepath.Join(venvsDir(), "."+skill+".lock") }

// venvState is one skill's venv: its folder, its interpreter and whether it
// matches the skill's requirements.txt now.
type venvState struct {
	Skill  string `json:"skill"`
	Dir    string `json:"dir"`
	Python string `json:"python"`
	// current; missing (never built, or its interpreter is gone); stale (requirements changed);
	// failed (the last build from these requirements failed, Error says why); unmanaged (a
	// folder kennel did not build is at Dir, so kennel never touches it)
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// requirementsOf reads a vault skill's requirements.txt; ok is false when the
// skill declares none.
func (v *vault) requirementsOf(skill string) (data []byte, ok bool, err error) {
	data, err = os.ReadFile(filepath.Join(v.dir, "skills", skill, venvRequirements))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return data, err == nil, err
}

func requirementsHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// venvOf is the state of skill's venv against the requirements data.
func venvOf(skill string, data []byte) venvState {
	dir := venvDir(skill)
	st := venvState{Skill: skill, Dir: dir, Python: filepath.Join(dir, "bin", "python"), State: "missing"}
	hash := requirementsHash(data)
	if _, err := os.Lstat(dir); err == nil {
		stamp, err := os.ReadFile(filepath.Join(dir, venvStamp))
		switch {
		case err != nil:
			st.State = "unmanaged"
			return st
		// Stat follows the link to the base interpreter: a removed Python reads missing.
		case !isFile(st.Python):
		case strings.TrimSpace(string(stamp)) == hash:
			st.State = "current"
			return st
		default:
			st.State = "stale"
		}
	}
	if b, err := os.ReadFile(venvFailedPath(skill)); err == nil {
		if h, msg, _ := strings.Cut(string(b), "\n"); h == hash {
			st.State, st.Error = "failed", strings.TrimSpace(msg)
		}
	}
	return st
}

// venvSkills lists the vault skills with requirements.txt that a live link
// on this machine reaches, each with its venv's state.
func (v *vault) venvSkills(cfg *Config) ([]venvState, error) {
	links, _, err := linkIndex(v, cfg)
	if err != nil {
		return nil, err
	}
	var out []venvState
	seen := map[string]bool{}
	for _, l := range links {
		name, ok := strings.CutPrefix(l.Item, "skills/")
		if !ok || l.Dangling || seen[name] {
			continue
		}
		seen[name] = true
		data, ok, err := v.requirementsOf(name)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, venvOf(name, data))
		}
	}
	slices.SortFunc(out, func(a, b venvState) int { return strings.Compare(a.Skill, b.Skill) })
	return out, nil
}

// uvCommand runs uv without the caller's virtualenv or conda selection, which
// would point it at another environment than the one being built.
var uvCommand = func(args ...string) *exec.Cmd {
	c := exec.Command("uv", args...)
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if k != "VIRTUAL_ENV" && k != "CONDA_PREFIX" && k != "UV_PROJECT_ENVIRONMENT" {
			c.Env = append(c.Env, e)
		}
	}
	return c
}

func runUV(args ...string) error {
	var out bytes.Buffer
	c := uvCommand(args...)
	c.Stdout, c.Stderr = &out, &out
	if err := c.Run(); err != nil {
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		return fmt.Errorf("uv %s: %v: %s", args[0], err, lines[len(lines)-1])
	}
	return nil
}

// buildVenv makes skill's venv match the requirements in the vault. It builds
// a relocatable venv beside the current one and swaps it in only once the
// install succeeded, so a failed build leaves the old venv working.
func (v *vault) buildVenv(skill string) (built bool, err error) {
	if err := os.MkdirAll(venvsDir(), 0o755); err != nil {
		return false, err
	}
	lock, err := os.OpenFile(venvLockPath(skill), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return false, err
	}
	// Read once: uv installs exactly these bytes and the stamp records their hash.
	data, ok, err := v.requirementsOf(skill)
	if err != nil || !ok {
		return false, err
	}
	// Another build may have finished while this one waited for the lock.
	switch st := venvOf(skill, data); st.State {
	case "current":
		return false, nil
	case "unmanaged":
		return false, fmt.Errorf("%s holds no %s, so kennel did not build it and leaves it alone; move it away, then run `kennel vault venv --build`", tilde(st.Dir), venvStamp)
	}
	hash := requirementsHash(data)
	next := filepath.Join(venvsDir(), "."+skill+".new")
	req := next + ".requirements.txt"
	fail := func(err error) (bool, error) {
		os.RemoveAll(next)
		os.WriteFile(venvFailedPath(skill), []byte(hash+"\n"+err.Error()+"\n"), 0o644)
		logf("vault venv: %s build failed: %v", skill, err)
		return false, err
	}
	if _, err := exec.LookPath("uv"); err != nil {
		return fail(fmt.Errorf("uv is not on PATH; install uv to build this venv"))
	}
	os.RemoveAll(next)
	defer os.Remove(req)
	if err := os.WriteFile(req, data, 0o644); err != nil {
		return fail(err)
	}
	if err := runUV("venv", "--quiet", "--relocatable", next); err != nil {
		return fail(err)
	}
	if err := runUV("pip", "sync", "--quiet", "--python", filepath.Join(next, "bin", "python"), req); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(next, venvStamp), []byte(hash+"\n"), 0o644); err != nil {
		return fail(err)
	}
	dir, old := venvDir(skill), filepath.Join(venvsDir(), "."+skill+".old")
	os.RemoveAll(old)
	if _, err := os.Lstat(dir); err == nil {
		if err := os.Rename(dir, old); err != nil {
			return fail(err)
		}
	}
	if err := os.Rename(next, dir); err != nil {
		os.Rename(old, dir)
		return fail(err)
	}
	os.RemoveAll(old)
	os.Remove(venvFailedPath(skill))
	logf("vault venv: built %s for %s from requirements %s", dir, skill, hash[:12])
	return true, nil
}

// pruneVenvs removes the venvs kennel built (those holding its stamp) for
// skills the vault no longer holds.
func (v *vault) pruneVenvs() {
	ents, _ := os.ReadDir(venvsDir())
	gone := func(skill string) bool {
		_, err := os.Lstat(filepath.Join(v.dir, "skills", skill))
		return errors.Is(err, fs.ErrNotExist)
	}
	for _, e := range ents {
		name := e.Name()
		// A removed skill's failure record and lock file go with its venv.
		if hidden, ok := strings.CutPrefix(name, "."); ok && !e.IsDir() {
			for _, ext := range []string{".failed", ".lock"} {
				if skill, ok := strings.CutSuffix(hidden, ext); ok && skill != "" && gone(skill) {
					os.Remove(filepath.Join(venvsDir(), name))
				}
			}
			continue
		}
		if !e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(venvsDir(), name, venvStamp)); err != nil {
			continue
		}
		if gone(name) {
			if os.RemoveAll(filepath.Join(venvsDir(), name)) == nil {
				logf("vault venv: removed %s; the vault no longer holds skills/%s", venvDir(name), name)
			}
		}
	}
}

// startVenvBuild runs `kennel vault venv --build` detached, so a sync that a
// hook runs under a time limit never waits on a package install.
var startVenvBuild = func() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	c := exec.Command(exe, "vault", "venv", "--build")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if c.Start() == nil {
		c.Process.Release()
	}
}

// afterSync starts a background build when a linked skill's venv is missing
// or stale and no build of it is running, and names the skills on stderr. A
// failed or unmanaged venv waits for `kennel vault venv --build` or a change to
// requirements.txt. It never builds itself.
func (v *vault) afterSync() {
	cfg, err := loadConfig()
	if err != nil {
		return
	}
	v.buildsAfterSync(cfg)
	v.permissionsAfterSync(cfg, func(s string) { fmt.Fprintln(os.Stderr, "kennel: "+s) })
	venvs, err := v.venvSkills(cfg)
	if err != nil {
		logf("vault venv: %v", err)
		return
	}
	var need []string
	for _, s := range venvs {
		if (s.State == "missing" || s.State == "stale") && !venvBuilding(s.Skill) {
			need = append(need, s.Skill)
		}
	}
	if len(need) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "kennel: building venv for %s in the background\n", strings.Join(need, ", "))
	startVenvBuild()
}

// venvBuilding reports whether a build holds skill's lock now.
func venvBuilding(skill string) bool {
	f, err := os.Open(venvLockPath(skill))
	if err != nil {
		return false
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return true
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// buildVenvs builds every linked skill's venv that is not current and
// removes the venvs of skills the vault no longer holds. Each failure is
// reported and the rest still build.
func (v *vault) buildVenvs(cfg *Config) int {
	v.pruneVenvs()
	venvs, err := v.venvSkills(cfg)
	if err != nil {
		return failf("%v", err)
	}
	code := 0
	for _, s := range venvs {
		if s.State == "current" {
			continue
		}
		if built, err := v.buildVenv(s.Skill); err != nil {
			fmt.Fprintf(os.Stderr, "kennel: %s venv: %v\n", s.Skill, err)
			code = 1
		} else if built {
			fmt.Printf("built %s\n", tilde(s.Dir))
		}
	}
	return code
}

// vaultVenv is `kennel vault venv <skill>`, which prints the skill's venv
// folder and its state, and `kennel vault venv --build`.
func vaultVenv(v *vault, args []string) int {
	const use = "usage: kennel vault venv <skill> | --build"
	if len(args) != 1 {
		return failf(use)
	}
	if args[0] == "--build" {
		unlockVault() // a build can take minutes; edits keep committing meanwhile
		cfg, err := loadConfig()
		if err != nil {
			return failf("%v", err)
		}
		return v.buildVenvs(cfg)
	}
	if strings.HasPrefix(args[0], "--") {
		return failf(use)
	}
	name := strings.TrimPrefix(args[0], "skills/")
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return failf("%s is not a skill name", args[0])
	}
	data, ok, err := v.requirementsOf(name)
	if err != nil {
		return failf("%v", err)
	}
	if !ok {
		return failf("skills/%s has no %s, so it has no venv", name, venvRequirements)
	}
	st := venvOf(name, data)
	fmt.Printf("%s  %s\n", st.Dir, st.State)
	return 0
}

// doctorVenvs reports each linked skill's venv that is not current, and uv
// missing when any needs building.
func doctorVenvs(v *vault, cfg *Config, note func(ok bool, format string, a ...any)) {
	venvs, err := v.venvSkills(cfg)
	if err != nil || len(venvs) == 0 {
		return
	}
	_, uvErr := exec.LookPath("uv")
	for _, s := range venvs {
		if s.State == "current" {
			note(true, "venv %s: current", tilde(s.Dir))
			continue
		}
		fix := "`kennel vault venv --build` builds it"
		switch {
		case s.State == "unmanaged":
			fix = "kennel did not build it; move it away, then `kennel vault venv --build`"
		case uvErr != nil:
			fix = "install uv, then `kennel vault venv --build`"
		case s.State == "failed":
			fix = s.Error + "; fix requirements.txt, or `kennel vault venv --build` retries"
		}
		note(false, "venv %s: %s; %s", tilde(s.Dir), s.State, fix)
	}
}
