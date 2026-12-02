package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// shellSafe matches a path a shell reads as one word with no quoting.
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./~+-]+$`)

// statusLineCommand is the statusLine command that runs script: bash and the
// path, written from ~ when it is under the home folder.
func statusLineCommand(script string) string {
	p := tilde(script)
	if !shellSafe.MatchString(p) {
		p = "'" + strings.ReplaceAll(script, "'", `'\''`) + "'"
	}
	return "bash " + p
}

// statusLineSetting is Claude's statusLine value in settings.json.
type statusLineSetting struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

// settingsWithStatusLine sets settings.json's statusLine to run command,
// keeping every other key's place and bytes. A statusLine already running
// command leaves current unchanged; one running anything else is an error
// naming it, so kennel never replaces a status line someone chose.
func settingsWithStatusLine(current []byte, command string) ([]byte, error) {
	src := bytes.TrimSpace(current)
	if len(src) == 0 {
		src = []byte("{}")
	}
	top := map[string]json.RawMessage{}
	if err := json.Unmarshal(src, &top); err != nil {
		return nil, err
	}
	keys, err := objectKeys(src, "")
	if err != nil {
		return nil, err
	}
	if raw, ok := top["statusLine"]; ok {
		var cur statusLineSetting
		if err := json.Unmarshal(raw, &cur); err != nil {
			return nil, fmt.Errorf("statusLine: %v", err)
		}
		if cur.Type == "command" && cur.Command == command {
			return current, nil
		}
		return nil, fmt.Errorf("statusLine already runs %q", cur.Command)
	}
	top["statusLine"], _ = marshalRaw(statusLineSetting{Type: "command", Command: command})
	return orderedJSON(current, src, append(keys, "statusLine"), top)
}

// installStatusLine links a vault status line into Claude's home and points
// settings.json's statusLine at it. It checks both before changing either.
func installStatusLine(v *vault, rel, scope string) int {
	if scope != "global" {
		return failf("--project links skills; a status line installs in Claude's home")
	}
	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	dst, target := filepath.Join(toolBase(cfg, "claude"), filepath.Base(rel)), filepath.Join(v.dir, rel)
	settings := claudeSettingsPath(cfg)
	cur, err := os.ReadFile(settings)
	if err != nil && !os.IsNotExist(err) {
		return failf("%v", err)
	}
	want, err := settingsWithStatusLine(cur, statusLineCommand(dst))
	if err != nil {
		return failf("%s: %v; nothing was changed", tilde(settings), err)
	}
	linked := false
	if _, err := os.Lstat(dst); err == nil {
		if got, _ := os.Readlink(dst); got != target {
			return failf("%s already exists; nothing was moved", tilde(dst))
		}
		linked = true
	}
	if !linked {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return failf("%v", err)
		}
		if err := os.Symlink(target, dst); err != nil {
			return failf("%v", err)
		}
		logf("vault install: linked %s -> %s", dst, target)
	}
	recordVaultLink(dst, target)
	wrote := !bytes.Equal(want, cur)
	if wrote {
		if err := writeAtomic(settings, want); err != nil {
			return failf("linked %s, but writing %s failed: %v", tilde(dst), tilde(settings), err)
		}
		logf("vault install: %s statusLine runs %s", settings, statusLineCommand(dst))
	}
	if linked && !wrote {
		fmt.Printf("Already installed: %s → %s\n", tilde(dst), tilde(target))
		return 0
	}
	fmt.Printf("Installed %s for claude\n  %s → %s\n  statusLine: %s\n", rel, tilde(dst), tilde(target), statusLineCommand(dst))
	return 0
}

// statusLineEntry is one status line a harness shows, or the compat table's
// unsupported cell for a harness that runs none kennel can act on.
type statusLineEntry struct {
	Command string `json:"command,omitempty"`
	Script  string `json:"script,omitempty"` // the file inside Claude's folder the command runs
	Link    string `json:"link,omitempty"`   // where Script links to
	Vault   string `json:"vault,omitempty"`  // the vault item Script links to
	File    string `json:"file,omitempty"`   // the settings file holding it
	Support string `json:"support"`
	Reason  string `json:"reason,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// statusLines reads the statusLine of each settings file Claude reads in
// scope. Codex and pi get their compat cell in the Global block.
func (sc *harnessScope) statusLines(scope string) ([]statusLineEntry, error) {
	out := []statusLineEntry{}
	cell, err := compatCell("statusline", sc.harness)
	if err != nil {
		return nil, err
	}
	if cell.Support == Unsupported {
		if scope == "global" {
			out = append(out, statusLineEntry{Support: string(cell.Support), Reason: cell.Reason})
		}
		return out, nil
	}
	files, scriptDir := []string{sc.in(scope, "settings.json")}, sc.in(scope)
	if scope == "project" {
		files, scriptDir = []string{sc.in(scope, ".claude", "settings.json"), sc.in(scope, ".claude", "settings.local.json")}, sc.in(scope, ".claude")
	}
	vaultRoot, _ := filepath.EvalSymlinks(vaultAt().dir)
	for _, f := range files {
		var s struct {
			StatusLine *statusLineSetting `json:"statusLine"`
		}
		ok, err := readJSON(f, &s)
		if err != nil {
			out = append(out, statusLineEntry{File: f, Support: string(cell.Support), Problem: err.Error()})
			continue
		}
		if !ok || s.StatusLine == nil {
			continue
		}
		e := statusLineEntry{Command: s.StatusLine.Command, File: f, Support: string(cell.Support)}
		// Only a script inside Claude's own folder counts: the command is a
		// settings file's text, and a project's settings come with its repo.
		if p := scriptIn(e.Command, scriptDir); isFile(p) {
			e.Script = p
		}
		if e.Script != "" {
			e.Link, _ = os.Readlink(e.Script)
			if real, err := filepath.EvalSymlinks(e.Script); err == nil && vaultRoot != "" && strings.HasPrefix(real, vaultRoot+"/") {
				e.Vault = strings.TrimPrefix(real, vaultRoot+"/")
			}
		}
		out = append(out, e)
	}
	return out, nil
}
