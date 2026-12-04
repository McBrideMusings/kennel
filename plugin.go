package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// A Claude Code plugin kept as a vault skill: a folder in a Claude skills
// folder holding .claude-plugin/plugin.json, which Claude loads as plugin
// <name>@skills-dir with its hooks. kennel syncs and links it as a skill;
// its hooks join Claude's hook list for Codex and pi.

const (
	pluginManifest    = ".claude-plugin/plugin.json"
	pluginMarketplace = "skills-dir"
)

// isPlugin reports whether a skill folder is a Claude plugin.
func isPlugin(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, pluginManifest))
	return err == nil
}

// pluginDirs lists the plugin folders in a Claude skills folder, sorted.
func pluginDirs(skills string) []string {
	ents, err := os.ReadDir(skills)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		p := filepath.Join(skills, e.Name())
		if !strings.HasPrefix(e.Name(), ".") && isDir(p) && isPlugin(p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// claudeSkillsDir is the skills folder in Claude's base home.
func claudeSkillsDir(cfg *Config) string { return filepath.Join(toolBase(cfg, "claude"), "skills") }

type pluginManifestFile struct {
	Name  string          `json:"name"`
	Hooks json.RawMessage `json:"hooks"`
}

// readPluginManifest reads a plugin's name and the raw hooks field of its
// plugin.json.
func readPluginManifest(dir string) (pluginManifestFile, error) {
	var m pluginManifestFile
	data, err := os.ReadFile(filepath.Join(dir, pluginManifest))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%s: %v", pluginManifest, err)
	}
	if m.Name == "" {
		return m, fmt.Errorf("%s has no name", pluginManifest)
	}
	return m, nil
}

// pluginHookSources returns the hooks objects a plugin declares, each as
// {"hooks": {...}} bytes with the file it came from: hooks/hooks.json when
// present, then plugin.json's hooks field, which Claude merges with it (a
// path relative to the plugin, an inline object, or an array of either).
func pluginHookSources(dir string, m pluginManifestFile) ([][2]string, error) {
	var out [][2]string
	read := func(rel string) error {
		p := filepath.Join(dir, filepath.Clean("/" + rel)[1:])
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out = append(out, [2]string{p, string(data)})
		return nil
	}
	if err := read("hooks/hooks.json"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var one func(raw json.RawMessage) error
	one = func(raw json.RawMessage) error {
		var s string
		var arr []json.RawMessage
		switch {
		case json.Unmarshal(raw, &s) == nil:
			if filepath.Clean(strings.TrimPrefix(s, "./")) == "hooks/hooks.json" {
				return nil
			}
			return read(s)
		case json.Unmarshal(raw, &arr) == nil:
			for _, a := range arr {
				if err := one(a); err != nil {
					return err
				}
			}
			return nil
		default:
			// an inline object is the same {"hooks": {...}} shape as a file,
			// or the events map itself
			var probe map[string]json.RawMessage
			if err := json.Unmarshal(raw, &probe); err != nil {
				return fmt.Errorf("%s hooks: %v", pluginManifest, err)
			}
			if _, ok := probe["hooks"]; !ok {
				raw, _ = json.Marshal(map[string]json.RawMessage{"hooks": raw})
			}
			out = append(out, [2]string{filepath.Join(dir, pluginManifest), string(raw)})
			return nil
		}
	}
	if len(m.Hooks) > 0 && string(m.Hooks) != "null" {
		if err := one(m.Hooks); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// pluginRootForms are the spellings of the plugin root a hook command
// carries, longest first so the quoted form wins.
var pluginRootForms = []string{`"${CLAUDE_PLUGIN_ROOT}"/`, `${CLAUDE_PLUGIN_ROOT}/`, `$CLAUDE_PLUGIN_ROOT/`}

// pluginHooks lists the hook handlers of every plugin in a Claude skills
// folder that its home leaves enabled, plugin by plugin, each event's groups
// in file order. A plugin whose
// files fail to read stands as one handler carrying the problem.
func pluginHooks(skills string) []hookHandler {
	var out []hookHandler
	for _, dir := range pluginDirs(skills) {
		name := filepath.Base(dir)
		source := filepath.Join(dir, pluginManifest)
		bad := func(err error) {
			out = append(out, hookHandler{Event: "problem", Plugin: name, PluginRoot: dir, Source: source, Tag: tagClaudeOnly, Problem: err.Error()})
		}
		m, err := readPluginManifest(dir)
		if err != nil {
			bad(err)
			continue
		}
		name = m.Name
		// a plugin its home turns off runs nowhere, so its hooks leave Claude's list
		if on, err := pluginEnabled(filepath.Dir(skills), name+"@"+pluginMarketplace); err == nil && !on {
			continue
		}
		srcs, err := pluginHookSources(dir, m)
		if err != nil {
			bad(err)
			continue
		}
		tags := map[string][2]string{}
		groups := 0 // groups numbered across the plugin's sources
		for _, src := range srcs {
			data := []byte(src[1])
			var s claudeSettings
			err := json.Unmarshal(data, &s)
			var events []string
			if err == nil {
				events, err = objectKeys(data, "hooks")
			}
			if err != nil {
				source = src[0]
				bad(fmt.Errorf("%s: %v", tilde(src[0]), err))
				continue
			}
			base := groups
			for _, ev := range events {
				groups = max(groups, base+len(s.Hooks[ev]))
				for gi, g := range s.Hooks[ev] {
					for _, h := range g.Hooks {
						if h.Type != "command" {
							continue
						}
						hh := hookHandler{Event: ev, Group: base + gi, Matcher: g.Matcher, Command: h.Command, Timeout: h.Timeout, Tag: tagClaudeOnly, Plugin: name, PluginRoot: dir, Source: src[0]}
						if hh.Script = pluginScript(h.Command, dir); hh.Script != "" {
							t, ok := tags[hh.Script]
							if !ok {
								tag, err := readTag(hh.Script)
								t = [2]string{tag, ""}
								if err != nil {
									t[1] = err.Error()
								}
								tags[hh.Script] = t
							}
							hh.Tag, hh.Problem = t[0], t[1]
						}
						out = append(out, hh)
					}
				}
			}
		}
	}
	return out
}

// pluginScript is the absolute path of the script a plugin hook command
// runs from the plugin's folder, or "".
func pluginScript(command, dir string) string {
	for _, f := range pluginRootForms {
		command = strings.ReplaceAll(command, f, dir+"/")
	}
	return scriptIn(command, dir)
}

// pluginDataDir is where Claude keeps a skills-folder plugin's data, in the
// home whose skills folder holds root: its id <name>@skills-dir with the @
// written as -.
func pluginDataDir(root, name string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(root)), "plugins", "data", name+"-"+pluginMarketplace)
}

// pluginEnabled reports whether a Claude home runs <name>@skills-dir: a
// skills-folder plugin is on unless that home's settings.json sets its
// enabledPlugins entry to false.
func pluginEnabled(home, id string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(home, "settings.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	var s struct {
		EnabledPlugins map[string]any `json:"enabledPlugins"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return false, fmt.Errorf("%s: %v", tilde(filepath.Join(home, "settings.json")), err)
	}
	return s.EnabledPlugins[id] != false, nil
}

// validatePlugin runs `claude plugin validate --json` on a plugin folder and
// returns its first error, "" when it passes. The run gets a throwaway
// CLAUDE_CONFIG_DIR, deleted after, since claude writes .claude.json into
// the home it starts in and doctor writes nothing.
func validatePlugin(claude, dir string) (string, error) {
	tmp, err := os.MkdirTemp("", "kennel-validate-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	c := exec.Command(claude, "plugin", "validate", "--json", dir)
	c.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+tmp)
	out, runErr := c.Output()
	var rep struct {
		Success  bool `json:"success"`
		Manifest struct {
			File   string `json:"file"`
			Errors []struct {
				Path    string `json:"path"`
				Message string `json:"message"`
			} `json:"errors"`
		} `json:"manifest"`
		Contents []struct {
			File   string `json:"file"`
			Errors []struct {
				Path    string `json:"path"`
				Message string `json:"message"`
			} `json:"errors"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(out, &rep); err != nil {
		if runErr != nil {
			return "", fmt.Errorf("claude plugin validate: %v", runErr)
		}
		return "", fmt.Errorf("claude plugin validate: %v", err)
	}
	if rep.Success && runErr == nil {
		return "", nil
	}
	for _, e := range rep.Manifest.Errors {
		return fmt.Sprintf("%s: %s: %s", tilde(rep.Manifest.File), e.Path, e.Message), nil
	}
	for _, c := range rep.Contents {
		for _, e := range c.Errors {
			return fmt.Sprintf("%s: %s: %s", tilde(c.File), e.Path, e.Message), nil
		}
	}
	return "failed with no error listed", nil
}

// doctorPlugins checks each plugin in every Claude home's skills folder:
// `claude plugin validate` passes it, and that home's settings.json leaves
// <name>@skills-dir enabled. Without claude on PATH it skips the validation
// and says so.
func doctorPlugins(cfg *Config, r *doctorReport) {
	homes := []string{toolBase(cfg, "claude")}
	for _, prof := range cfg.profileNames() {
		if h := cfg.Profiles[prof]["claude"]; h != "" && !slices.Contains(homes, h) {
			homes = append(homes, h)
		}
	}
	claude, lookErr := exec.LookPath("claude")
	validated := map[string][2]string{} // real folder -> its first error, or a run error
	found, unvalidated := false, 0
	for _, home := range homes {
		for _, dir := range pluginDirs(filepath.Join(home, "skills")) {
			found = true
			m, err := readPluginManifest(dir)
			if err != nil {
				r.note(false, "%s: %v", tilde(dir), err)
				continue
			}
			if lookErr != nil {
				unvalidated++
			} else {
				real, _ := filepath.EvalSymlinks(dir)
				v, ok := validated[real]
				if !ok {
					msg, err := validatePlugin(claude, dir)
					v = [2]string{msg, ""}
					if err != nil {
						v[1] = err.Error()
					}
					validated[real] = v
				}
				if v[1] != "" || v[0] != "" {
					r.note(false, "%s: claude plugin validate: %s", tilde(dir), v[0]+v[1])
					continue
				}
			}
			id := m.Name + "@" + pluginMarketplace
			on, err := pluginEnabled(home, id)
			switch {
			case err != nil:
				r.note(false, "%v", err)
			case !on:
				r.note(false, "%s: %s/settings.json turns %s off (enabledPlugins)", tilde(dir), tilde(home), id)
			default:
				r.note(true, "%s: Claude in %s loads %s", tilde(dir), tilde(home), id)
			}
		}
	}
	if !found {
		r.info("no plugins in any Claude skills folder")
	}
	if unvalidated > 0 {
		r.info("claude is not on PATH, so %d plugin(s) went without `claude plugin validate`", unvalidated)
	}
}
