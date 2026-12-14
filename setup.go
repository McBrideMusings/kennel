package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// kennelSkill is the skill setup writes into every harness found here; it
// ships in the binary so it always describes this version's commands.
//
//go:embed skill/SKILL.md
var kennelSkill []byte

// skillMarker is a line in kennelSkill; a SKILL.md without it is someone
// else's, and setup never overwrites it.
const skillMarker = "<!-- written by kennel setup apply, which replaces this file -->"

// kennelHookTimeout is the seconds Claude gives kennel's own hooks; a sync
// against an unreachable home gives up on its own well inside it.
const kennelHookTimeout = 30

// setupOutput is one file setup writes and what is on disk now. Problem,
// when set, is why setup leaves the file alone.
type setupOutput struct {
	Target  string
	Path    string
	Want    []byte
	Current []byte
	Exists  bool
	Problem string
}

func (o setupOutput) changed() bool {
	return o.Problem == "" && (!o.Exists || !bytes.Equal(o.Want, o.Current))
}

// kennelHookGroup is one group of kennel's own handlers in settings.json.
type kennelHookGroup struct {
	Matcher string         `json:"matcher,omitempty"`
	Hooks   []codexHandler `json:"hooks"`
}

// contextHookTimeout is the seconds Claude gives the context hook; its
// detections stop on their own at contextBudget.
const contextHookTimeout = 10

// kennelClaudeHooks are the handlers kennel owns in Claude's settings.json:
// the edit hook always, the session-start sync only when a home is set, and
// the context hook only when a context injects text.
func kennelClaudeHooks(exe string, sync, contexts bool) map[string]kennelHookGroup {
	run := func(args string, timeout int) codexHandler {
		return codexHandler{Type: "command", Command: shellQuote(exe) + " " + args, Timeout: timeout}
	}
	out := map[string]kennelHookGroup{"PostToolUse": {Matcher: "Edit|Write|MultiEdit", Hooks: []codexHandler{run("hook vault", kennelHookTimeout)}}}
	var start []codexHandler
	if sync {
		start = append(start, run("vault sync", kennelHookTimeout))
	}
	if contexts {
		start = append(start, run("hook context", contextHookTimeout))
	}
	if len(start) > 0 {
		out["SessionStart"] = kennelHookGroup{Hooks: start}
	}
	return out
}

// claudeSettingsJSON returns settings.json with every handler kennel owns
// replaced by kennelClaudeHooks, appended last in its event. Every other key,
// event and group keeps its place and bytes; the result is indented two
// spaces. When nothing differs but whitespace, current comes back unchanged.
func claudeSettingsJSON(current []byte, exe string, sync, contexts bool) ([]byte, error) {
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
	events := map[string][]json.RawMessage{}
	var evOrder []string
	if raw, ok := top["hooks"]; ok {
		if err := json.Unmarshal(raw, &events); err != nil {
			return nil, fmt.Errorf("hooks: %v", err)
		}
		if evOrder, err = objectKeys(src, "hooks"); err != nil {
			return nil, err
		}
	} else {
		keys = append(keys, "hooks")
	}
	for _, ev := range evOrder {
		var kept []json.RawMessage
		emptied := false
		for _, raw := range events[ev] {
			var g map[string]json.RawMessage
			if err := json.Unmarshal(raw, &g); err != nil {
				return nil, fmt.Errorf("hooks %s: %v", ev, err)
			}
			var hs []json.RawMessage
			if err := json.Unmarshal(g["hooks"], &hs); err != nil && g["hooks"] != nil {
				return nil, fmt.Errorf("hooks %s: %v", ev, err)
			}
			var keep []json.RawMessage
			for _, h := range hs {
				var c struct {
					Command string `json:"command"`
				}
				json.Unmarshal(h, &c)
				if !kennelOwn(c.Command) {
					keep = append(keep, h)
				}
			}
			switch {
			case len(keep) == len(hs):
				kept = append(kept, raw)
			case len(keep) == 0:
				emptied = true
			default:
				g["hooks"], _ = marshalRaw(keep)
				b, _ := marshalRaw(g)
				kept = append(kept, b)
			}
		}
		if len(kept) == 0 && emptied {
			delete(events, ev)
			continue
		}
		events[ev] = kept
	}
	for _, ev := range []string{"SessionStart", "PostToolUse"} {
		g, ok := kennelClaudeHooks(exe, sync, contexts)[ev]
		if !ok {
			continue
		}
		if !slices.Contains(evOrder, ev) {
			evOrder = append(evOrder, ev)
		}
		b, _ := marshalRaw(g)
		events[ev] = append(events[ev], b)
	}

	var hooks bytes.Buffer
	hooks.WriteByte('{')
	n := 0
	for _, ev := range evOrder {
		groups, ok := events[ev]
		if !ok {
			continue
		}
		if n > 0 {
			hooks.WriteByte(',')
		}
		n++
		k, _ := marshalRaw(ev)
		hooks.Write(k)
		hooks.WriteString(":[")
		for i, g := range groups {
			if i > 0 {
				hooks.WriteByte(',')
			}
			hooks.Write(g)
		}
		hooks.WriteByte(']')
	}
	hooks.WriteByte('}')
	top["hooks"] = hooks.Bytes()
	return orderedJSON(current, src, keys, top)
}

// orderedJSON writes top's values as one object in keys' order, indented two
// spaces. When nothing differs from src but whitespace, current comes back
// unchanged, so a settings file kennel rewrites keeps its bytes.
func orderedJSON(current, src []byte, keys []string, top map[string]json.RawMessage) ([]byte, error) {
	var flat bytes.Buffer
	flat.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			flat.WriteByte(',')
		}
		kb, _ := marshalRaw(k)
		flat.Write(kb)
		flat.WriteByte(':')
		flat.Write(top[k])
	}
	flat.WriteByte('}')
	var out bytes.Buffer
	if err := json.Indent(&out, flat.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	var was bytes.Buffer
	if json.Indent(&was, src, "", "  ") == nil && bytes.Equal(append(was.Bytes(), '\n'), out.Bytes()) {
		return current, nil
	}
	return out.Bytes(), nil
}

// skillOutputs are the kennel skill's SKILL.md in the global skills folder of
// every harness whose home exists on this machine.
func skillOutputs(cfg *Config) []setupOutput {
	var out []setupOutput
	for _, h := range harnessNames {
		if !isDir(toolBase(cfg, h)) {
			continue
		}
		sc, err := resolveScope(cfg, "global", h)
		if err != nil {
			out = append(out, setupOutput{Target: h + " skill", Problem: err.Error()})
			continue
		}
		dir := filepath.Join(sc.skillDirs("global")[0], "kennel")
		o := setupOutput{Target: h + " skill", Path: filepath.Join(dir, "SKILL.md"), Want: kennelSkill}
		if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			o.Problem = "is a link, not kennel's own folder; setup leaves it"
			out = append(out, o)
			continue
		}
		cur, err := os.ReadFile(o.Path)
		switch {
		case err != nil && !errors.Is(err, os.ErrNotExist):
			o.Problem = err.Error()
		case err == nil && !bytes.Contains(cur, []byte(skillMarker)):
			o.Problem = "was not written by kennel setup; setup leaves it"
		}
		o.Current, o.Exists = cur, err == nil
		out = append(out, o)
	}
	return out
}

// hookUnit is one set of homes kennel writes hook files for: the base homes
// (profile ""), or a profile whose home holds its own settings.json,
// hooks.json or pi extension instead of linking the base's. Codex and pi
// hooks come from the handlers of claude's home, which is the base's when the
// profile has no settings.json of its own.
type hookUnit struct {
	profile           string
	claude, codex, pi string // the home, "" when this unit writes nothing for the tool
	claudeSrc         string // the Claude home the codex and pi files take their handlers from
}

// hookUnits lists the base unit, then each profile that owns a file.
func hookUnits(cfg *Config) []hookUnit {
	base := hookUnit{claude: toolBase(cfg, "claude"), claudeSrc: toolBase(cfg, "claude")}
	if t, ok := cfg.Tools["codex"]; ok {
		base.codex = t.Base
	}
	base.pi = filepath.Dir(filepath.Dir(piExtensionPath(cfg)))
	units := []hookUnit{base}
	for _, prof := range cfg.profileNames() {
		u := hookUnit{profile: prof, claudeSrc: base.claude}
		for _, t := range []struct {
			tool, entry string
			dst         *string
		}{{"claude", "settings.json", &u.claude}, {"codex", "hooks.json", &u.codex}, {"pi", "extensions", &u.pi}} {
			h := cfg.Profiles[prof][t.tool]
			if _, ok := cfg.Tools[t.tool]; !ok || h == "" {
				continue
			}
			if items, _ := cfg.sharedItems(prof, t.tool); !slices.Contains(items, t.entry) {
				*t.dst = h
			}
		}
		if u.claude != "" {
			u.claudeSrc = u.claude
		}
		if u.claude != "" || u.codex != "" || u.pi != "" {
			units = append(units, u)
		}
	}
	return units
}

// label names a unit's file in a report.
func (u hookUnit) label(target string) string {
	if u.profile == "" {
		return target
	}
	return target + " (" + u.profile + ")"
}

// planSetup computes every file setup owns. It writes nothing. Codex's and
// pi's hooks come from settings.json as setup would leave it, so one apply
// carries kennel's own handlers through to both. Each profile home that owns
// a file gets its own copy, built from its own Claude home's handlers.
func planSetup(cfg *Config, exe string) ([]setupOutput, []hookHandler, error) {
	var out []setupOutput
	var handlers []hookHandler
	remote, err := vaultRemote()
	if err != nil {
		return nil, nil, err
	}
	for _, u := range hookUnits(cfg) {
		unitHandlers := handlers
		// No Claude home here: setup writes no settings.json, and Codex and pi
		// get no Claude hooks to share.
		if u.claude != "" && isDir(u.claude) {
			path := claudeSettingsIn(u.claude)
			cur, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, nil, err
			}
			exists := err == nil
			want, err := claudeSettingsJSON(cur, exe, remote != "", cfg.hasContextText())
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %v", tilde(path), err)
			}
			out = append(out, setupOutput{Target: u.label("claude hooks"), Path: path, Want: want, Current: cur, Exists: exists})
			if unitHandlers, err = parseClaudeHooks(cfg, u.claude, want); err != nil {
				return nil, nil, err
			}
			unitHandlers = append(unitHandlers, pluginHooks(filepath.Join(u.claude, "skills"))...)
			if u.profile == "" {
				handlers = unitHandlers
			}
		}
		if u.codex != "" && cfg.writesHooks("codex") {
			var codex []hookHandler
			for _, h := range unitHandlers {
				if h.sharedIn(cfg, "codex") {
					codex = append(codex, h)
				}
			}
			path := codexHooksIn(u.codex)
			cur, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, nil, err
			}
			exists := err == nil
			want, err := codexHooksJSON(cur, codex, hooksDirIn(u.claudeSrc), exe)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %v", path, err)
			}
			out = append(out, setupOutput{Target: u.label("codex hooks"), Path: path, Want: want, Current: cur, Exists: exists})
		}
		if u.pi != "" && cfg.writesHooks("pi") {
			path := piExtensionIn(u.pi)
			cur, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, nil, err
			}
			out = append(out, setupOutput{Target: u.label("pi hooks"), Path: path, Want: piExtension(exe, cfg.Hooks.Pi, u.claudeSrc), Current: cur, Exists: err == nil})
		}
	}
	out = append(out, skillOutputs(cfg)...)
	return out, handlers, nil
}

// writeSetup writes each file setup owns whose bytes change; doctor --fix
// runs it too.
func writeSetup(cfg *Config, outs []setupOutput) int {
	problems := 0
	var trust *codexTrust
	for _, o := range outs {
		if strings.HasPrefix(o.Target, "codex hooks") && o.Problem == "" {
			trust = openCodexTrust(cfg) // reads each entry's trust before the write moves it
			defer trust.close()
		}
	}
	for _, o := range outs {
		switch {
		case o.Problem != "":
			fmt.Fprintf(os.Stderr, "kennel: %s %s %s\n", o.Target, tilde(o.Path), o.Problem)
			problems++
			continue
		case !o.changed():
			if !fixing { // doctor --fix reports only what it wrote
				fmt.Printf("unchanged %-12s %s\n", o.Target, tilde(o.Path))
			}
			continue
		}
		if err := writeAtomic(o.Path, o.Want); err != nil {
			return failf("write %s: %v", o.Path, err)
		}
		logf("setup: wrote %s for %s (%d bytes)", o.Path, o.Target, len(o.Want))
		fmt.Fprintf(confirm(), "wrote     %-12s %s\n", o.Target, tilde(o.Path))
	}
	if trust != nil {
		problems += trust.apply()
	}
	if problems > 0 {
		return 1
	}
	return 0
}

// hookList prints the hooks target's generated file runs, as JSON; the pi
// extension reads it when pi starts.
func hookList(cfg *Config, target, claudeHome string) int {
	exe, err := selfPath()
	if err != nil {
		return failf("%v", err)
	}
	handlers, err := readClaudeHooks(cfg, claudeHome)
	if err != nil {
		return failf("%v", err)
	}
	type item struct {
		Event   string `json:"event"`
		Matcher string `json:"matcher"`
		Command string `json:"command"`
		Script  string `json:"script"`
		Tag     string `json:"tag"`
	}
	items := []item{}
	for _, h := range handlers {
		if h.sharedIn(cfg, target) {
			items = append(items, item{h.Event, h.Matcher, h.wrapped(exe, target), h.Script, h.Tag})
		}
	}
	b, _ := json.MarshalIndent(items, "", "  ")
	fmt.Println(string(b))
	return 0
}

// printHookTable prints every Claude hook kennel reads, its tag and the
// tools it goes to, and returns how many carry a problem.
func printHookTable(cfg *Config, handlers []hookHandler) int {
	problems := 0
	fmt.Printf("Opt-in ([hooks] in %s): codex=%v pi=%v; contexts inject text: %v\n", tilde(cfg.Path), cfg.Hooks.Codex, cfg.Hooks.Pi, cfg.hasContextText())
	fmt.Printf("Claude hooks (%s)\n", tilde(claudeSettingsPath(cfg)))
	for _, h := range handlers {
		name := filepath.Base(h.Script)
		switch {
		case h.Plugin != "" && h.Script != "":
			name = "plugin " + h.Plugin + ": " + name
		case h.Plugin != "":
			name = "plugin " + h.Plugin + ": " + trunc(h.Command, 24)
		case h.Script == "":
			if !kennelOwn(h.Command) {
				continue
			}
			name = "kennel " + ownSubcommand(h.Command)
		}
		where := []string{}
		for _, t := range []string{"codex", "pi"} {
			if h.sharedIn(cfg, t) {
				where = append(where, t)
			}
		}
		to := "claude only"
		if len(where) > 0 {
			to = "→ " + strings.Join(where, ", ")
		}
		m := h.Matcher
		if m == "" {
			m = "*"
		}
		line := fmt.Sprintf("  %-12s %-18s %-12s %-40s %s", h.Event, trunc(m, 18), h.Tag, name, to)
		if h.Problem != "" {
			line += "  [" + h.Problem + "]"
			problems++
		}
		fmt.Println(line)
	}
	return problems
}

func setupPlan(cfg *Config, outs []setupOutput, handlers []hookHandler) int {
	problems := printHookTable(cfg, handlers)
	fmt.Println("Files")
	for _, o := range outs {
		state := "unchanged"
		switch {
		case o.Problem != "":
			state = "left: " + o.Problem
			problems++
		case o.changed():
			state = "would write"
		}
		fmt.Printf("  %-12s %-40s %s\n", o.Target, tilde(o.Path), state)
	}
	if problems > 0 {
		fmt.Fprintf(os.Stderr, "kennel: %d problem(s) above; scripts with one stay claude-only\n", problems)
		return 1
	}
	return 0
}
