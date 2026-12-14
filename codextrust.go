package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Codex runs a hooks.json entry only while config.toml's
// [hooks.state."<home>/hooks.json:<event>:<group>:<index>"] trusted_hash
// equals the entry's hash. Kennel asks Codex itself, through `codex
// app-server`, for each entry's key, hash and status, and has Codex write the
// trust, so kennel never computes Codex's hash or edits its config.toml.

// codexCommand starts `codex app-server` for one Codex home; tests replace it.
var codexCommand = func(home string) *exec.Cmd {
	cmd := exec.Command("codex", "app-server")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
	return cmd
}

// codexTimeout bounds one app-server session, so a hung Codex cannot hang
// doctor or setup.
const codexTimeout = 20 * time.Second

// codexHook is one hooks.json entry as Codex's hooks/list reports it.
type codexHook struct {
	Key         string `json:"key"`
	EventName   string `json:"eventName"`
	CurrentHash string `json:"currentHash"`
	TrustStatus string `json:"trustStatus"`
	Source      string `json:"source"`
	SourcePath  string `json:"sourcePath"`
	Command     string `json:"command"`
}

// codexServer is one running `codex app-server` with CODEX_HOME set to home.
type codexServer struct {
	home   string
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr bytes.Buffer
	timer  *time.Timer
	next   int
	stop   sync.Once
}

// startCodex resolves home first: Codex keys and reports every entry under
// CODEX_HOME's real path.
func startCodex(home string) (*codexServer, error) {
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	s := &codexServer{home: filepath.Clean(home), cmd: codexCommand(home)}
	s.cmd.Stderr = &s.stderr
	s.cmd.WaitDelay = 2 * time.Second // a child of codex holding the pipes cannot hang Wait
	var err error
	if s.in, err = s.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	s.out = bufio.NewReader(out)
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	s.timer = time.AfterFunc(codexTimeout, func() { s.cmd.Process.Kill() })
	if _, err := s.call("initialize", map[string]any{"clientInfo": map[string]string{"name": "kennel", "version": "0"}}); err != nil {
		s.close()
		return nil, err
	}
	if err := s.send(map[string]any{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *codexServer) send(m any) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = s.in.Write(append(b, '\n'))
	return err
}

// call sends one request and returns its result, skipping the
// notifications and server requests that arrive in between.
func (s *codexServer) call(method string, params any) (json.RawMessage, error) {
	s.next++
	id := s.next
	if err := s.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, s.fail(method, err)
	}
	for {
		line, err := s.out.ReadBytes('\n')
		if err != nil {
			return nil, s.fail(method, err)
		}
		var m struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(line, &m) != nil || m.ID == nil || *m.ID != id || m.Method != "" {
			continue
		}
		if m.Error != nil {
			return nil, fmt.Errorf("codex %s: %s", method, m.Error.Message)
		}
		return m.Result, nil
	}
}

// fail stops codex before reading its stderr, which Wait finishes copying.
func (s *codexServer) fail(method string, err error) error {
	s.close()
	if last := strings.TrimSpace(s.stderr.String()); last != "" {
		lines := strings.Split(last, "\n")
		return fmt.Errorf("codex %s: %v (%s)", method, err, lines[len(lines)-1])
	}
	return fmt.Errorf("codex %s: %v", method, err)
}

func (s *codexServer) close() {
	s.stop.Do(func() {
		s.timer.Stop()
		s.in.Close()
		s.cmd.Process.Kill()
		s.cmd.Wait()
	})
}

// hooksPath is the hooks.json whose entries this home's keys name.
func (s *codexServer) hooksPath() string { return filepath.Join(s.home, "hooks.json") }

// hooks lists the entries of this home's hooks.json, leaving out every other
// source (session flags, plugins, managed layers).
func (s *codexServer) hooks() ([]codexHook, error) {
	raw, err := s.call("hooks/list", map[string]any{"cwds": []string{"/"}})
	if err != nil {
		return nil, err
	}
	var res struct {
		Data []struct {
			Hooks []codexHook `json:"hooks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("codex hooks/list: %v", err)
	}
	var out []codexHook
	for _, d := range res.Data {
		for _, h := range d.Hooks {
			if h.Source == "user" && h.SourcePath == s.hooksPath() {
				out = append(out, h)
			}
		}
	}
	return out, nil
}

// state returns the trusted_hash of every hooks.state key naming this
// home's hooks.json.
func (s *codexServer) state() (map[string]string, error) {
	raw, err := s.call("config/read", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res struct {
		Config struct {
			Hooks struct {
				State map[string]struct {
					TrustedHash string `json:"trusted_hash"`
				} `json:"state"`
			} `json:"hooks"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("codex config/read: %v", err)
	}
	out := map[string]string{}
	for k, v := range res.Config.Hooks.State {
		if strings.HasPrefix(k, s.hooksPath()+":") {
			out[k] = v.TrustedHash
		}
	}
	return out, nil
}

// codexEdit sets one key's trusted_hash, or drops the key when Hash is "".
type codexEdit struct{ Key, Hash string }

func (s *codexServer) write(edits []codexEdit) error {
	var list []map[string]any
	for _, e := range edits {
		key := "hooks.state." + tomlBasicString(e.Key)
		if e.Hash == "" {
			list = append(list, map[string]any{"keyPath": key, "mergeStrategy": "replace", "value": nil})
		} else {
			list = append(list, map[string]any{"keyPath": key + ".trusted_hash", "mergeStrategy": "upsert", "value": e.Hash})
		}
	}
	_, err := s.call("config/batchWrite", map[string]any{"edits": list})
	return err
}

// tomlBasicString quotes a key for a Codex key path.
func tomlBasicString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}

// codexKennelEntry reports whether a hooks.json command is one kennel
// generates: kennel's own subcommands, its wrapper, or a script in Claude's
// hooks folder. codexHooksJSON replaces every such entry on each write.
func codexKennelEntry(command string, dirs ...string) bool {
	for _, dir := range dirs {
		if namesHooksDir(command, dir) {
			return true
		}
	}
	return kennelOwn(command) || kennelWrapped(command)
}

// claudeHooksDirs are the hooks folders of the base Claude home and of every
// profile's, since each profile home may hold its own scripts.
func claudeHooksDirs(cfg *Config) []string {
	dirs := []string{hooksDir(cfg)}
	for _, prof := range cfg.profileNames() {
		if h := cfg.Profiles[prof]["claude"]; h != "" {
			dirs = append(dirs, hooksDirIn(h))
		}
	}
	return dirs
}

// codexTrustEdits returns the edits that leave one home's hooks.state
// right: every entry kennel wrote trusted at its current hash; every other
// entry trusted only when its event and hash read trusted before the write,
// and otherwise left as it was if it kept its key; every key with no entry
// dropped. state holds only this home's keys.
func codexTrustEdits(before, after []codexHook, state map[string]string, ours func(string) bool) []codexEdit {
	trustedBefore := map[[2]string]bool{}
	keyBefore := map[string]string{}
	for _, h := range before {
		keyBefore[h.Key] = h.CurrentHash
		if h.TrustStatus == "trusted" && !ours(h.Command) {
			trustedBefore[[2]string{h.EventName, h.CurrentHash}] = true
		}
	}
	want := map[string]string{} // key → hash; "" drops it
	for _, h := range after {
		switch {
		case ours(h.Command), trustedBefore[[2]string{h.EventName, h.CurrentHash}]:
			want[h.Key] = h.CurrentHash
		case keyBefore[h.Key] == h.CurrentHash:
			if v, ok := state[h.Key]; ok {
				want[h.Key] = v
			}
		default:
			want[h.Key] = ""
		}
	}
	for k := range state {
		if _, ok := want[k]; !ok {
			want[k] = ""
		}
	}
	var edits []codexEdit
	for k, v := range want {
		cur, ok := state[k]
		if (v == "" && ok) || (v != "" && cur != v) {
			edits = append(edits, codexEdit{k, v})
		}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].Key < edits[j].Key })
	return edits
}

// codexTrustHomes are the Codex homes whose hooks.json is the one kennel
// reads: the tool's base and each profile home, whether it links or owns hooks.json.
func codexTrustHomes(cfg *Config) []string {
	t, ok := cfg.Tools["codex"]
	if !ok || !cfg.writesHooks("codex") {
		return nil
	}
	homes := []string{t.Base}
	for _, prof := range cfg.profileNames() {
		h := cfg.Profiles[prof]["codex"]
		if h != "" {
			homes = append(homes, h)
		}
	}
	var out []string
	for _, h := range homes {
		real, err := filepath.EvalSymlinks(h)
		if err == nil && isDir(real) && !slices.Contains(out, real) {
			out = append(out, real)
		}
	}
	return out
}

// codexMissing reports that the codex binary is not installed here, so
// nothing runs Codex's hooks and there is nothing to trust.
func codexMissing(err error) bool { return errors.Is(err, exec.ErrNotFound) }

// codexTrust carries each home's entries from before a hooks.json write to
// the trust step after it.
type codexTrust struct {
	dirs  []string
	homes []*codexServer
	prior map[*codexServer][]codexHook
	err   error
}

// openCodexTrust starts one app-server per home and reads each home's
// entries before the write.
func openCodexTrust(cfg *Config) *codexTrust {
	t := &codexTrust{dirs: claudeHooksDirs(cfg), prior: map[*codexServer][]codexHook{}}
	for _, home := range codexTrustHomes(cfg) {
		s, err := startCodex(home)
		if err == nil {
			t.prior[s], err = s.hooks()
			t.homes = append(t.homes, s)
		}
		if err != nil {
			t.err = err
			break
		}
	}
	return t
}

// apply trusts each home's kennel entries after the write, then reads them
// back; it returns how many homes it could not bring to trusted.
func (t *codexTrust) apply() int {
	if codexMissing(t.err) {
		fmt.Fprintln(confirm(), "          codex is not on PATH; Codex hook trust is set once it is and `kennel doctor --fix` runs")
		return 0
	}
	if t.err != nil {
		fmt.Fprintf(os.Stderr, "kennel: codex hook trust: %v\n", t.err)
		return 1
	}
	ours := func(c string) bool { return codexKennelEntry(c, t.dirs...) }
	problems := 0
	for _, s := range t.homes {
		if err := s.trust(t.prior[s], ours); err != nil {
			fmt.Fprintf(os.Stderr, "kennel: codex hook trust in %s: %v\n", tilde(s.home), err)
			problems++
		}
	}
	return problems
}

func (t *codexTrust) close() {
	for _, s := range t.homes {
		s.close()
	}
}

func (s *codexServer) trust(before []codexHook, ours func(string) bool) error {
	after, err := s.hooks()
	if err != nil {
		return err
	}
	state, err := s.state()
	if err != nil {
		return err
	}
	edits := codexTrustEdits(before, after, state, ours)
	if len(edits) == 0 {
		return nil
	}
	if err := s.write(edits); err != nil {
		return err
	}
	set, dropped := 0, 0
	for _, e := range edits {
		if e.Hash == "" {
			dropped++
		} else {
			set++
		}
	}
	logf("setup: codex hook trust in %s: %d set, %d dropped", s.home, set, dropped)
	fmt.Fprintf(confirm(), "trusted   %-12s %s (%d set, %d stale dropped)\n", "codex hooks", tilde(s.hooksPath()), set, dropped)
	return s.checkTrusted(ours)
}

// checkTrusted returns an error naming each kennel entry Codex does not
// read as trusted.
func (s *codexServer) checkTrusted(ours func(string) bool) error {
	_, bad, err := s.kennelTrust(ours)
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		return fmt.Errorf("still not trusted: %s", strings.Join(bad, ", "))
	}
	return nil
}

// kennelTrust counts this home's kennel entries and lists each one Codex
// does not read as trusted, as "<key> <status>".
func (s *codexServer) kennelTrust(ours func(string) bool) (n int, bad []string, err error) {
	hooks, err := s.hooks()
	if err != nil {
		return 0, nil, err
	}
	for _, h := range hooks {
		if !ours(h.Command) {
			continue
		}
		n++
		if h.TrustStatus != "trusted" {
			bad = append(bad, tilde(h.Key)+" "+h.TrustStatus)
		}
	}
	return n, bad, nil
}

// doctorCodexTrust notes, for each Codex home kennel writes hooks for,
// whether Codex reads every kennel entry in hooks.json as trusted. It asks
// only a home Codex has already run in: app-server creates its state files
// in a fresh home, and doctor writes nothing.
func doctorCodexTrust(cfg *Config, r *doctorReport) {
	ours := func(c string) bool { return codexKennelEntry(c, claudeHooksDirs(cfg)...) }
	for _, home := range codexTrustHomes(cfg) {
		if _, err := os.Stat(filepath.Join(home, "installation_id")); err != nil {
			r.info("Codex has not run in %s yet, so its hook trust goes unchecked", tilde(home))
			continue
		}
		s, err := startCodex(home)
		if codexMissing(err) {
			r.info("codex is not on PATH, so Codex hook trust goes unchecked")
			return
		}
		if err != nil {
			r.note(false, "codex hook trust in %s: %v", tilde(home), err)
			continue
		}
		n, bad, err := s.kennelTrust(ours)
		s.close()
		want, ferr := fileKennelEntries(filepath.Join(home, "hooks.json"), ours)
		switch {
		case err != nil:
			r.note(false, "codex hook trust in %s: %v", tilde(home), err)
		case ferr != nil:
			r.note(false, "codex hook trust in %s: %v", tilde(home), ferr)
		case n < want:
			r.note(false, "codex lists %d of the %d kennel entries in %s, so their trust goes unchecked", n, want, tilde(filepath.Join(home, "hooks.json")))
		case len(bad) > 0:
			for _, b := range bad {
				r.note(false, "codex hook %s: Codex skips it until trusted; run `kennel doctor --fix`", b)
			}
		default:
			r.note(true, "codex hook trust: %d kennel entries trusted in %s", n, tilde(filepath.Join(home, "hooks.json")))
		}
	}
}

// fileKennelEntries counts the kennel entries in a hooks.json on disk; a
// missing file has none.
func fileKennelEntries(path string, ours func(string) bool) (int, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var f struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return 0, fmt.Errorf("%s: %v", tilde(path), err)
	}
	n := 0
	for _, groups := range f.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				if ours(h.Command) {
					n++
				}
			}
		}
	}
	return n, nil
}
