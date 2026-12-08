package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/BurntSushi/toml"
)

var realCodexCommand = func(home string) *exec.Cmd {
	cmd := exec.Command("codex", "app-server")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
	return cmd
}

func fakeCodexCommand(home string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "KENNEL_FAKE_CODEX=1", "CODEX_HOME="+home)
	return cmd
}

// fakeCodex answers hooks/list, config/read and config/batchWrite the way
// codex app-server does, keyed and hashed by entry content, over
// $CODEX_HOME/hooks.json and config.toml.
func fakeCodex() {
	home := os.Getenv("CODEX_HOME")
	os.WriteFile(filepath.Join(home, "installation_id"), []byte("fake"), 0o644) // codex makes it on every start
	cfgPath := filepath.Join(home, "config.toml")
	hooksPath := filepath.Join(home, "hooks.json")
	readCfg := func() map[string]any {
		m := map[string]any{}
		toml.DecodeFile(cfgPath, &m)
		return m
	}
	state := func(m map[string]any) map[string]any {
		hooks, _ := m["hooks"].(map[string]any)
		if hooks == nil {
			hooks = map[string]any{}
			m["hooks"] = hooks
		}
		st, _ := hooks["state"].(map[string]any)
		if st == nil {
			st = map[string]any{}
			hooks["state"] = st
		}
		return st
	}
	keyPath := regexp.MustCompile(`^hooks\.state\."([^"]+)"(\.trusted_hash)?$`)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		var req struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		var result any = map[string]any{}
		switch req.Method {
		case "hooks/list":
			st := state(readCfg())
			var f struct {
				Hooks map[string][]struct {
					Matcher string            `json:"matcher"`
					Hooks   []json.RawMessage `json:"hooks"`
				} `json:"hooks"`
			}
			b, _ := os.ReadFile(hooksPath)
			json.Unmarshal(b, &f)
			hooks := []map[string]any{}
			for ev, groups := range f.Hooks {
				for gi, g := range groups {
					for hi, raw := range g.Hooks {
						var c struct {
							Command string `json:"command"`
						}
						json.Unmarshal(raw, &c)
						var compact bytes.Buffer
						json.Compact(&compact, raw)
						sum := sha256.Sum256([]byte(ev + "\x00" + g.Matcher + "\x00" + compact.String()))
						hash := "sha256:" + hex.EncodeToString(sum[:])
						key := fmt.Sprintf("%s:%s:%d:%d", hooksPath, snake(ev), gi, hi)
						status := "untrusted"
						if t, ok := st[key].(map[string]any); ok {
							status = "modified"
							if t["trusted_hash"] == hash {
								status = "trusted"
							}
						}
						hooks = append(hooks, map[string]any{"key": key, "eventName": ev, "currentHash": hash, "trustStatus": status,
							"source": "user", "sourcePath": hooksPath, "command": c.Command})
					}
				}
			}
			hooks = append(hooks, map[string]any{"key": "/<session-flags>/config.toml:stop:0:0", "source": "sessionFlags",
				"sourcePath": "/<session-flags>/config.toml", "trustStatus": "untrusted", "command": "wheel pane report idle"})
			result = map[string]any{"data": []any{map[string]any{"hooks": hooks}}}
		case "config/read":
			result = map[string]any{"config": readCfg()}
		case "config/batchWrite":
			var p struct {
				Edits []struct {
					KeyPath string `json:"keyPath"`
					Value   any    `json:"value"`
				} `json:"edits"`
			}
			json.Unmarshal(req.Params, &p)
			m := readCfg()
			st := state(m)
			for _, e := range p.Edits {
				k := keyPath.FindStringSubmatch(e.KeyPath)
				switch {
				case k == nil:
					panic("fake codex: unknown key path " + e.KeyPath)
				case e.Value == nil:
					delete(st, k[1])
				default:
					st[k[1]] = map[string]any{"trusted_hash": e.Value}
				}
			}
			var buf bytes.Buffer
			toml.NewEncoder(&buf).Encode(m)
			os.WriteFile(cfgPath, buf.Bytes(), 0o644) // follows a symlinked config.toml, as Codex does
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
		os.Stdout.Write(append(b, '\n'))
	}
}

func snake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// codexEntries is each hooks.json entry of a home, by command, as Codex
// reads it.
func codexEntries(t *testing.T, home string) map[string]codexHook {
	t.Helper()
	s, err := startCodex(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	hooks, err := s.hooks()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]codexHook{}
	for _, h := range hooks {
		out[h.Command] = h
	}
	return out
}

func codexState(t *testing.T, home string) map[string]string {
	t.Helper()
	s, err := startCodex(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	st, err := s.state()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// doctor --fix trusts every entry kennel wrote, in the base and in a
// profile home sharing hooks.json and config.toml, at the hash Codex reads;
// carries another tool's trusted entry to the key it moves to; leaves other
// tools' untrusted entries untrusted; drops keys for positions that are
// gone; and doctor reports a kennel entry Codex would skip.
func TestCodexHookTrust(t *testing.T) {
	t.Run("fake", func(t *testing.T) { testCodexHookTrust(t) })
	t.Run("real", func(t *testing.T) {
		if _, err := exec.LookPath("codex"); err != nil {
			t.Skip("codex is not on PATH")
		}
		codexCommand = realCodexCommand
		defer func() { codexCommand = fakeCodexCommand }()
		testCodexHookTrust(t)
	})
}

func testCodexHookTrust(t *testing.T) {
	h, _ := hookSandbox(t, "[hooks]\ncodex = true\n[profiles.work]\ncodex = { home = \"~/.codex-work\", shared = [\"hooks.json\", \"config.toml\"] }\n")
	base, work := filepath.Join(h, ".codex"), filepath.Join(h, ".codex-work")
	os.WriteFile(filepath.Join(base, "config.toml"), []byte("# mine\n[features]\nhooks = true\n"), 0o644)
	// work is a link: Codex keys its entries under the real path.
	os.MkdirAll(filepath.Join(h, "real-work"), 0o755)
	if err := os.Symlink(filepath.Join(h, "real-work"), work); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	// Plain doctor starts no Codex in a home Codex never ran in, so it
	// writes nothing there.
	if out, _ := quiet(t, func() int { return cmdDoctor(cfg, nil) }); !strings.Contains(out, "Codex has not run in ~/.codex yet") {
		t.Fatalf("doctor in a fresh home:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(base, "installation_id")); err == nil {
		t.Fatal("plain doctor started Codex in a fresh home")
	}
	const canvas = "canvas hook pre && echo <ok>"
	// canvas shares a group with old-guard, which kennel replaces, so
	// canvas moves from pre_tool_use:0:1 to 0:0. Trust it where it is now.
	before := codexEntries(t, base)
	s, _ := startCodex(base)
	if err := s.write([]codexEdit{{before[canvas].Key, before[canvas].CurrentHash}, {base + "/hooks.json:stop:7:0", "sha256:stale"}}); err != nil {
		t.Fatal(err)
	}
	s.close()
	if !strings.HasSuffix(before[canvas].Key, ":pre_tool_use:0:1") {
		t.Fatalf("canvas starts at %s", before[canvas].Key)
	}

	fix := func() string {
		errOut, _ := capture(t, &os.Stderr, func() int {
			quiet(t, func() int { return cmdDoctor(cfg, []string{"--fix"}) })
			return 0
		})
		return errOut
	}
	check := func(when string) {
		t.Helper()
		for _, home := range []string{base, work} {
			entries := codexEntries(t, home)
			kennel := 0
			for cmd, e := range entries {
				switch {
				case codexKennelEntry(cmd, hooksDir(cfg)):
					kennel++
					if e.TrustStatus != "trusted" {
						t.Fatalf("%s: kennel entry %s is %s", when, e.Key, e.TrustStatus)
					}
				case cmd == canvas && home == base: // trusted in the base only
					if e.TrustStatus != "trusted" || !strings.HasSuffix(e.Key, ":pre_tool_use:0:0") {
						t.Fatalf("%s: canvas lost its trust when it moved: %+v", when, e)
					}
				default:
					if e.TrustStatus == "trusted" {
						t.Fatalf("%s: kennel trusted another tool's entry %s (%s)", when, e.Key, cmd)
					}
				}
			}
			if kennel == 0 {
				t.Fatalf("%s: no kennel entries in %s", when, home)
			}
			keys := map[string]bool{}
			for _, e := range entries {
				keys[e.Key] = true
			}
			for k := range codexState(t, home) {
				if !keys[k] {
					t.Fatalf("%s: stale key %s left in hooks.state", when, k)
				}
			}
		}
	}

	if errOut := fix(); !strings.Contains(errOut, "trusted   codex hooks") {
		t.Fatalf("doctor --fix did not trust:\n%s", errOut)
	}
	if fi, err := os.Lstat(filepath.Join(work, "config.toml")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("work's config.toml is no longer a link: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(base, "config.toml")); !strings.Contains(string(b), "hooks = true") {
		t.Fatalf("config.toml lost a setting:\n%s", b)
	}
	check("first fix")
	if out, code := quiet(t, func() int { return cmdDoctor(cfg, nil) }); strings.Contains(out, "FAIL  codex hook") || !strings.Contains(out, "kennel entries trusted in ~/real-work/hooks.json") {
		t.Fatalf("doctor after fix (exit %d):\n%s", code, out)
	}

	// A new Claude hook ahead of the others shifts every generated key in
	// PreToolUse; removing one drops a position.
	settings := filepath.Join(h, ".claude", "settings.json")
	os.WriteFile(filepath.Join(h, ".claude", "hooks", "first.sh"), []byte("#!/bin/bash\n# kennel-hook: portable\ncat >/dev/null\n"), 0o755)
	b, _ := os.ReadFile(settings)
	os.WriteFile(settings, []byte(strings.Replace(string(b), `"PreToolUse": [`, `"PreToolUse": [
      {"matcher": "Grep", "hooks": [{"type": "command", "command": "bash ~/.claude/hooks/first.sh"}]},`, 1)), 0o644)
	fix()
	check("after adding a hook")
	b, _ = os.ReadFile(settings)
	os.WriteFile(settings, []byte(strings.Replace(string(b), `{"matcher": "Bash", "hooks": [{"type": "command", "command": "bash ~/.claude/hooks/guard.sh"}]},`, "", 1)), 0o644)
	fix()
	check("after removing a hook")

	// A trust that went stale outside kennel is a doctor failure --fix repairs.
	var key string
	for cmd, e := range codexEntries(t, base) {
		if codexKennelEntry(cmd, hooksDir(cfg)) {
			key = e.Key
		}
	}
	s, _ = startCodex(base)
	s.write([]codexEdit{{key, "sha256:0000"}})
	s.close()
	if out, code := quiet(t, func() int { return cmdDoctor(cfg, nil) }); code != 1 || !strings.Contains(out, "FAIL  codex hook ~/.codex/hooks.json:") || !strings.Contains(out, " modified: Codex skips it") {
		t.Fatalf("doctor missed a stale trust (exit %d):\n%s", code, out)
	}
	fix()
	check("after repairing a stale trust")
}

// The edit plan alone: kennel's entries take their hash, another tool's
// keep exactly the trust they had, and keys with no entry go.
func TestCodexTrustEdits(t *testing.T) {
	ours := func(c string) bool { return strings.HasPrefix(c, "kennel") }
	before := []codexHook{
		{Key: "p:stop:0:0", EventName: "stop", CurrentHash: "F", TrustStatus: "trusted", Command: "foreign"},
		{Key: "p:stop:1:0", EventName: "stop", CurrentHash: "U", TrustStatus: "modified", Command: "unloved"},
		{Key: "p:stop:2:0", EventName: "stop", CurrentHash: "K", TrustStatus: "trusted", Command: "kennel a"},
	}
	after := []codexHook{
		{Key: "p:stop:0:0", EventName: "stop", CurrentHash: "K2", TrustStatus: "untrusted", Command: "kennel b"},
		{Key: "p:stop:1:0", EventName: "stop", CurrentHash: "U", TrustStatus: "modified", Command: "unloved"},
		{Key: "p:stop:2:0", EventName: "stop", CurrentHash: "F", TrustStatus: "untrusted", Command: "foreign"},
		{Key: "p:stop:3:0", EventName: "stop", CurrentHash: "N", TrustStatus: "untrusted", Command: "newcomer"},
	}
	state := map[string]string{"p:stop:0:0": "F", "p:stop:1:0": "old", "p:stop:2:0": "K", "p:stop:3:0": "N", "p:stop:9:0": "gone"}
	got := fmt.Sprint(codexTrustEdits(before, after, state, ours))
	want := "[{p:stop:0:0 K2} {p:stop:2:0 F} {p:stop:3:0 } {p:stop:9:0 }]"
	if got != want {
		t.Fatalf("edits\n got %s\nwant %s", got, want)
	}
}

// A Codex that dies at start fails with its last stderr line; -race checks
// the read waits for codex to be reaped.
func TestCodexStartFailureNamesStderr(t *testing.T) {
	codexCommand = func(home string) *exec.Cmd {
		return exec.Command("sh", "-c", "echo first >&2; echo bad config >&2; exit 1")
	}
	defer func() { codexCommand = fakeCodexCommand }()
	if _, err := startCodex(t.TempDir()); err == nil || !strings.Contains(err.Error(), "(bad config)") {
		t.Fatalf("err = %v", err)
	}
}
