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
