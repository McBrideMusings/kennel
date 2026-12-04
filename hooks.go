package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Claude Code's hooks run under Codex and pi when the config opts in. Each
// hook script carries a tag line near its top:
//
//	# kennel-hook: portable   runs unchanged on Codex's and pi's payloads
//	# kennel-hook: adapter    an edit guard that needs apply_patch split per file
//
// A script with no tag line is claude-only and never leaves Claude. kennel's
// own handlers (kennel hook vault, kennel vault sync, kennel hook context) need no tag: the edit
// hook goes everywhere as an adapter, the sync as portable.

const (
	tagPortable   = "portable"
	tagAdapter    = "adapter"
	tagClaudeOnly = "claude-only"
	tagScanLines  = 20
)

var tagLine = regexp.MustCompile(`^#\s*kennel-hook:\s*(\S+)\s*$`)

// ownCommand is a whole command that is one binary running `hook vault`,
// `hook context` or `vault sync` (or the older `vault hook`, `context hook`), the binary bare or single-quoted; wrappedCommand is a
// generated `<kennel> hook <tool> -- /bin/sh -c '<command>'` entry.
var (
	ownCommand     = regexp.MustCompile(`^\s*('[^']*'|[^\s'"]+)\s+(hook\s+vault|hook\s+context|vault\s+hook|vault\s+sync|context\s+hook)\s*$`)
	wrappedCommand = regexp.MustCompile(`^\s*('[^']*'|[^\s'"]+)\s+hook\s+(codex|pi)\s+--\s+/bin/sh\s+-c\s+('.*')\s*$`)
)

// isKennelBinary reports whether a command word names kennel: its base
// name is kennel or this running binary's.
func isKennelBinary(word string) bool {
	base := filepath.Base(strings.Trim(word, "'"))
	if base == "kennel" {
		return true
	}
	exe, err := selfPath()
	return err == nil && base == filepath.Base(exe)
}

// kennelOwn reports whether a hook command is kennel's own vault hook or
// sync or context hook, as setup writes it in Claude's settings.json or wraps it for Codex.
// A command that only mentions kennel, or runs something else, is not.
func kennelOwn(command string) bool { return ownSubcommand(command) != "" }

// ownSubcommand is the kennel subcommand a kennel-own hook command runs
// ("hook vault", "vault sync" or "hook context"), unwrapping a generated
// Codex or pi entry; "" for any other command. The older spellings `vault
// hook` and `context hook` read as their `hook` forms.
func ownSubcommand(command string) string {
	if m := ownCommand.FindStringSubmatch(command); m != nil && isKennelBinary(m[1]) {
		sub := strings.Join(strings.Fields(m[2]), " ")
		switch sub {
		case "vault hook":
			return "hook vault"
		case "context hook":
			return "hook context"
		}
		return sub
	}
	if m := wrappedCommand.FindStringSubmatch(command); m != nil && isKennelBinary(m[1]) {
		if inner, ok := shellUnquote(m[3]); ok {
			return ownSubcommand(inner)
		}
	}
	return ""
}

// optedIn reports whether [hooks] carries Claude's shared hooks to target.
func (c *Config) optedIn(target string) bool {
	if target == "codex" {
		return c.Hooks.Codex
	}
	return c.Hooks.Pi
}

// writesHooks reports whether setup writes target's generated hook file:
// when [hooks] opts it in, or when a context injects text, so the
// session-start context reaches it without Claude's other hooks. Codex's
// file needs a [tools.codex] block; pi's a pi home on this machine.
func (c *Config) writesHooks(target string) bool {
	if c.optedIn(target) {
		return true
	}
	if !c.hasContextText() {
		return false
	}
	if target == "codex" {
		_, ok := c.Tools["codex"]
		return ok
	}
	return isDir(filepath.Dir(filepath.Dir(piExtensionPath(c))))
}

// sharedIn reports whether a handler goes into target's generated file:
// every shared handler under the [hooks] opt-in, else only the context hook.
func (h hookHandler) sharedIn(cfg *Config, target string) bool {
	if !h.shared(target) || !cfg.writesHooks(target) {
		return false
	}
	return cfg.optedIn(target) || ownSubcommand(h.Command) == "hook context"
}

// shellUnquote reverses shellQuote: one single-quoted word whose quotes
// are written '\''.
func shellUnquote(s string) (string, bool) {
	if len(s) < 2 || s[0] != '\'' || s[len(s)-1] != '\'' {
		return "", false
	}
	body := s[1 : len(s)-1]
	parts := strings.Split(body, `'\''`)
	for _, p := range parts {
		if strings.Contains(p, "'") {
			return "", false
		}
	}
	return strings.Join(parts, "'"), true
}

// codexEvents are the hook events Codex 0.163+ fires.
var codexEvents = map[string]bool{
	"SessionStart": true, "SessionEnd": true, "PreToolUse": true, "PermissionRequest": true,
	"PostToolUse": true, "PreCompact": true, "PostCompact": true, "UserPromptSubmit": true,
	"SubagentStart": true, "SubagentStop": true, "Stop": true, "Interrupt": true,
}

// piEvents are the Claude events pi's extension maps onto its own.
var piEvents = map[string]bool{"SessionStart": true, "PreToolUse": true, "PostToolUse": true}

// claudeDefaultTimeout is the seconds Claude Code gives a hook with no
// timeout; Codex's own default is 600, so generated entries carry Claude's.
const claudeDefaultTimeout = 60

// hookHandler is one command in Claude's settings.json hooks block.
type hookHandler struct {
	Event   string
	Group   int // index of its group inside the event, for stable grouping
	Matcher string
	Command string
	Timeout int
	Script  string // absolute path of the hook script it runs, "" when none
	Tag     string
	Problem string // an unreadable script or an unknown tag
	// Plugin names the plugin whose hooks file holds it, PluginRoot that
	// plugin's folder; all three "" for a settings.json handler.
	Plugin     string
	PluginRoot string
	Source     string // the plugin file holding it: hooks/hooks.json, another hooks file, or plugin.json
}

type claudeSettings struct {
	Hooks map[string][]claudeHookGroup `json:"hooks"`
}

// claudeHookGroup is one matcher and its handlers under an event.
type claudeHookGroup struct {
	Matcher string `json:"matcher"`
	Hooks   []struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	} `json:"hooks"`
}

// hooksDir is where Claude's hook scripts live.
func hooksDir(cfg *Config) string { return filepath.Join(toolBase(cfg, "claude"), "hooks") }

// hooksDirForms lists every spelling of the hooks directory a command can
// carry: the absolute path, ~/…, $HOME/… and ${HOME}/….
func hooksDirForms(dir string) []string {
	forms := []string{dir + "/"}
	if t := tilde(dir); strings.HasPrefix(t, "~/") {
		forms = append(forms, t+"/", "$HOME"+t[1:]+"/", "${HOME}"+t[1:]+"/")
	}
	return forms
}

// scriptIn returns the absolute path of the first script a command names
// inside dir, or "". A path in quotes runs to the closing quote, so it may
// hold spaces; a path that leaves dir through .. is not inside it.
func scriptIn(command, dir string) string {
	best, at := "", -1
	for _, form := range hooksDirForms(dir) {
		i := strings.Index(command, form)
		if i < 0 || (at >= 0 && i >= at) {
			continue
		}
		rest := command[i+len(form):]
		end := strings.IndexAny(rest, " \t'\";|&)")
		if i > 0 && (command[i-1] == '\'' || command[i-1] == '"') {
			end = strings.IndexByte(rest, command[i-1])
		}
		if end < 0 {
			end = len(rest)
		}
		p := filepath.Join(dir, rest[:end])
		if end > 0 && strings.HasPrefix(p, filepath.Clean(dir)+"/") {
			best, at = p, i
		}
	}
	return best
}

// namesHooksDir reports whether a command points into the hooks directory;
// those, and kennel's own vault commands, are the entries kennel owns in
// Codex's hooks.json.
func namesHooksDir(command, dir string) bool {
	for _, form := range hooksDirForms(dir) {
		if strings.Contains(command, form) {
			return true
		}
	}
	return false
}

// readTag returns a script's tag from its first lines; no tag is claude-only.
func readTag(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return tagClaudeOnly, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 0; n < tagScanLines && sc.Scan(); n++ {
		if m := tagLine.FindStringSubmatch(sc.Text()); m != nil {
			switch m[1] {
			case tagPortable, tagAdapter, tagClaudeOnly:
				return m[1], nil
			}
			return tagClaudeOnly, fmt.Errorf("unknown tag %q (portable, adapter or claude-only)", m[1])
		}
	}
	return tagClaudeOnly, sc.Err()
}

// claudeSettingsPath is Claude's settings.json in its base home.
func claudeSettingsPath(cfg *Config) string {
	return filepath.Join(toolBase(cfg, "claude"), "settings.json")
}

// readClaudeHooks lists every handler Claude runs from its base home:
// settings.json's, in file order within each event, then each plugin's in
// its skills folder. A missing settings.json holds no handlers.
func readClaudeHooks(cfg *Config) ([]hookHandler, error) {
	var out []hookHandler
	data, err := os.ReadFile(claudeSettingsPath(cfg))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if out, err = parseClaudeHooks(cfg, data); err != nil {
			return nil, err
		}
	}
	return append(out, pluginHooks(claudeSkillsDir(cfg))...), nil
}

// parseClaudeHooks is readClaudeHooks over settings.json's bytes.
func parseClaudeHooks(cfg *Config, data []byte) ([]hookHandler, error) {
	path := claudeSettingsPath(cfg)
	var s claudeSettings
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s: %v", tilde(path), err)
	}
	// encoding/json loses the object's key order, so read the event names
	// in file order separately.
	events, err := objectKeys(data, "hooks")
	if err != nil {
		return nil, fmt.Errorf("%s: %v", tilde(path), err)
	}
	dir := hooksDir(cfg)
	tags := map[string][2]string{}
	var out []hookHandler
	for _, ev := range events {
		for gi, g := range s.Hooks[ev] {
			for _, h := range g.Hooks {
				if h.Type != "command" {
					continue
				}
				hh := hookHandler{Event: ev, Group: gi, Matcher: g.Matcher, Command: h.Command, Timeout: h.Timeout, Tag: tagClaudeOnly}
				if kennelOwn(h.Command) {
					hh.Tag = tagPortable
					if ev == "PostToolUse" {
						hh.Tag = tagAdapter
					}
				} else if hh.Script = scriptIn(h.Command, dir); hh.Script != "" {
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
	return out, nil
}

// objectKeys returns the keys of the object at data[field], or of data
// itself when field is "", in file order.
func objectKeys(data []byte, field string) ([]string, error) {
	raw := json.RawMessage(data)
	if field != "" {
		var top map[string]json.RawMessage
		if err := json.Unmarshal(data, &top); err != nil {
			return nil, err
		}
		var ok bool
		if raw, ok = top[field]; !ok {
			return nil, nil
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("%q is not an object", field)
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		keys = append(keys, t.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// shared reports whether a handler leaves Claude for the given target.
func (h hookHandler) shared(target string) bool {
	if h.Tag != tagPortable && h.Tag != tagAdapter {
		return false
	}
	if target == "codex" {
		return codexEvents[h.Event]
	}
	return piEvents[h.Event]
}

// wrapped is the command a target runs: the handler behind kennel's wrapper.
// The handler's command runs through /bin/sh -c as one quoted word, so a
// command carrying &&, | or ; stays wholly inside the wrapper.
// A plugin's handler first exports the variables Claude sets for it.
func (h hookHandler) wrapped(exe, target string) string {
	cmd := h.Command
	if h.PluginRoot != "" {
		cmd = "export CLAUDE_PLUGIN_ROOT=" + shellQuote(h.PluginRoot) + " CLAUDE_PLUGIN_DATA=" + shellQuote(pluginDataDir(h.PluginRoot, h.Plugin)) + "; " + cmd
	}
	return shellQuote(exe) + " hook " + target + " -- /bin/sh -c " + shellQuote(cmd)
}

// kennelWrapped reports whether a command is an entry kennel generated:
// its own wrapper around a Claude handler.
func kennelWrapped(command string) bool {
	m := wrappedCommand.FindStringSubmatch(command)
	return m != nil && isKennelBinary(m[1])
}

var editMatcher = regexp.MustCompile(`\b(Edit|Write|MultiEdit)\b`)

// codexMatcher adds apply_patch to a matcher naming Claude's edit tools,
// since Codex's one edit tool is apply_patch.
func codexMatcher(m string) string {
	if editMatcher.MatchString(m) && !strings.Contains(m, "apply_patch") {
		return m + "|apply_patch"
	}
	return m
}

// marshalRaw encodes without HTML escaping, so another tool's command
// carrying & < or > is written back byte for byte.
func marshalRaw(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func (h hookHandler) timeout() int {
	if h.Timeout > 0 {
		return h.Timeout
	}
	return claudeDefaultTimeout
}

// ---- Codex ----

func codexHooksPath(cfg *Config) string { return filepath.Join(cfg.Tools["codex"].Base, "hooks.json") }

type codexHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// codexHooksJSON returns hooks.json as it should be: every group and
// handler not pointing into Claude's hooks directory kept as it was, in
// place, and one generated group per Claude group with shared handlers
// appended after them in settings.json order. Output is indented with
// sorted keys, so the same inputs always give the same bytes.
func codexHooksJSON(current []byte, handlers []hookHandler, dir, exe string) ([]byte, error) {
	top := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(current)) > 0 {
		if err := json.Unmarshal(current, &top); err != nil {
			return nil, fmt.Errorf("hooks.json: %v", err)
		}
	}
	events := map[string][]map[string]json.RawMessage{}
	if raw, ok := top["hooks"]; ok {
		if err := json.Unmarshal(raw, &events); err != nil {
			return nil, fmt.Errorf("hooks.json hooks: %v", err)
		}
	}
	for ev, groups := range events {
		var kept []map[string]json.RawMessage
		for _, g := range groups {
			var hs []json.RawMessage
			if raw, ok := g["hooks"]; ok {
				if err := json.Unmarshal(raw, &hs); err != nil {
					return nil, fmt.Errorf("hooks.json %s: %v", ev, err)
				}
			}
			var keep []json.RawMessage
			for _, h := range hs {
				var c struct {
					Command string `json:"command"`
				}
				json.Unmarshal(h, &c)
				if !namesHooksDir(c.Command, dir) && !kennelOwn(c.Command) && !kennelWrapped(c.Command) {
					keep = append(keep, h)
				}
			}
			if len(keep) == 0 && len(hs) > 0 {
				continue
			}
			if len(keep) != len(hs) {
				b, _ := marshalRaw(keep)
				g["hooks"] = b
			}
			kept = append(kept, g)
		}
		events[ev] = kept
	}

	type key struct {
		ev     string
		plugin string
		gi     int
	}
	var order []key
	byGroup := map[key][]codexHandler{}
	matchers := map[key]string{}
	for _, h := range handlers {
		if !h.shared("codex") {
			continue
		}
		k := key{h.Event, h.Plugin, h.Group}
		if _, ok := byGroup[k]; !ok {
			order = append(order, k)
			matchers[k] = h.Matcher
		}
		byGroup[k] = append(byGroup[k], codexHandler{Type: "command", Command: h.wrapped(exe, "codex"), Timeout: h.timeout()})
	}
	for _, k := range order {
		g := map[string]json.RawMessage{}
		g["hooks"], _ = marshalRaw(byGroup[k])
		if matchers[k] != "" {
			g["matcher"], _ = marshalRaw(codexMatcher(matchers[k]))
		}
		events[k.ev] = append(events[k.ev], g)
	}
	for ev, groups := range events {
		if len(groups) == 0 {
			delete(events, ev)
		}
	}
	b, err := marshalRaw(events)
	if err != nil {
		return nil, err
	}
	top["hooks"] = b
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(top); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ---- pi ----

// piExtensionPath puts the extension in pi's base home when the config has a
// [tools.pi] block, as Codex's entries go in its base; profile homes reach it
// through `shared`. Without the block it goes where pi itself looks.
func piExtensionPath(cfg *Config) string {
	if t, ok := cfg.Tools["pi"]; ok {
		return filepath.Join(t.Base, "extensions", "kennel-hooks.ts")
	}
	dir := os.Getenv("PI_CODING_AGENT_DIR")
	if dir == "" {
		dir = filepath.Join(home(), ".pi", "agent")
	}
	return filepath.Join(dir, "extensions", "kennel-hooks.ts")
}

// piExtension is the one pi extension. It asks kennel for the shared
// handlers when it loads and runs each through `kennel hook pi`, so a change
// to Claude's hook list or tags reaches pi on its next start without a
// rewrite of this file.
//
// guards is the [hooks] pi opt-in: with it, a handler list that fails to
// load blocks every tool call, since no edit guard could run; without it the
// list holds only the context hook, and a failure only notifies.
func piExtension(exe string, guards bool) []byte {
	s := strings.ReplaceAll(piExtensionSource, "@KENNEL@", jsString(exe))
	return []byte(strings.ReplaceAll(s, "@GUARDS@", fmt.Sprint(guards)))
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

const piExtensionSource = `// Written by ` + "`kennel doctor --fix`" + `; a later fix overwrites it.
// Runs the Claude Code hooks tagged portable or adapter from pi's
// session_start, tool_call and tool_result events, each through ` + "`kennel hook pi`" + `.
// Context a SessionStart hook returns goes into the system prompt as the
// kennel-context section before every run.
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { spawn, spawnSync } from "node:child_process";

const KENNEL = @KENNEL@;
const GUARDS = @GUARDS@;
const CLAUDE_NAME: Record<string, string> = { bash: "Bash", edit: "Edit", write: "Write", read: "Read" };

type Handler = { event: string; matcher: string; command: string };
type Verdict = { decision?: string; reason?: string; context?: string; input?: Record<string, unknown> };

function matches(h: Handler, tool: string): boolean {
	if (!h.matcher || h.matcher === "*") return true;
	return new RegExp("^(?:" + h.matcher + ")$").test(tool);
}

// run rejects on any failure, and pi blocks a tool call whose handler throws.
function run(command: string, payload: object): Promise<Verdict> {
	return new Promise((resolve, reject) => {
		const child = spawn("/bin/sh", ["-c", command], { stdio: ["pipe", "pipe", "pipe"] });
		let out = "";
		let err = "";
		child.stdout.on("data", (d) => (out += d));
		child.stderr.on("data", (d) => (err += d));
		child.on("error", reject);
		child.on("close", (code) => {
			if (code !== 0) return reject(new Error("kennel hook exited " + code + ": " + err.trim()));
			try {
				resolve(out.trim() ? JSON.parse(out) : {});
			} catch (e) {
				reject(e);
			}
		});
		child.stdin.end(JSON.stringify(payload));
	});
}

export default function (pi: ExtensionAPI) {
	let handlers: Handler[] = [];
	let loadError = "";
	let context = "";
	const listed = spawnSync(KENNEL, ["hook", "list", "pi"], { encoding: "utf8" });
	try {
		if (listed.status !== 0) throw new Error((listed.stderr || String(listed.error)).trim());
		handlers = JSON.parse(listed.stdout);
	} catch (e) {
		loadError = String((e as Error).message ?? e);
	}

	pi.on("session_start", async (_event, ctx) => {
		if (loadError) return ctx.ui.notify("kennel hooks did not load: " + loadError, "error");
		for (const h of handlers) {
			if (h.event !== "SessionStart") continue;
			const payload = { hook_event_name: "SessionStart", source: "startup", cwd: ctx.cwd, session_id: ctx.sessionManager.getSessionId() };
			try {
				const v = await run(h.command, payload);
				if (v.context) context = context ? context + "\n\n" + v.context : v.context;
			} catch (e) {
				ctx.ui.notify("kennel hook failed: " + String((e as Error).message ?? e), "error");
			}
		}
	});

	pi.on("before_agent_start", async (event) => {
		if (context) event.systemPromptOptions.sections["kennel-context"] = context;
		return undefined;
	});

	pi.on("tool_call", async (event, ctx) => {
		// Without the list no guard runs, so every call is blocked until it loads.
		if (loadError && GUARDS) return { block: true, reason: "kennel hooks did not load: " + loadError };
		const tool = CLAUDE_NAME[event.toolName] ?? event.toolName;
		for (const h of handlers) {
			if (h.event !== "PreToolUse" || !matches(h, tool)) continue;
			const payload = { hook_event_name: "PreToolUse", tool_name: event.toolName, tool_input: event.input, cwd: ctx.cwd, session_id: ctx.sessionManager.getSessionId() };
			const v = await run(h.command, payload);
			if (v.decision === "deny") return { block: true, reason: v.reason };
			if (v.decision === "ask" && !(ctx.hasUI && (await ctx.ui.confirm("Hook asks", v.reason ?? "")))) {
				return { block: true, reason: v.reason };
			}
			if (v.input) Object.assign(event.input, v.input);
		}
		return undefined;
	});

	pi.on("tool_result", async (event, ctx) => {
		const tool = CLAUDE_NAME[event.toolName] ?? event.toolName;
		const notes: string[] = [];
		for (const h of handlers) {
			if (h.event !== "PostToolUse" || !matches(h, tool)) continue;
			const payload = { hook_event_name: "PostToolUse", tool_name: event.toolName, tool_input: event.input, tool_response: event.content, cwd: ctx.cwd, session_id: ctx.sessionManager.getSessionId() };
			try {
				const v = await run(h.command, payload);
				if (v.context) notes.push(v.context);
			} catch (e) {
				ctx.ui.notify("kennel hook failed: " + String((e as Error).message ?? e), "error");
			}
		}
		if (notes.length === 0) return undefined;
		return { content: [...(event.content ?? []), { type: "text", text: notes.join("\n") }] };
	});
}
`

// writeAtomic replaces the file a path resolves to (following a symlink, so
// a profile home's link to the base file stays a link) with data.
func writeAtomic(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".kennel-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func selfPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot find this binary's path: %v", err)
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return exe, nil
}

// unsharedHookHomes names each profile home that never sees a generated hook
// file: the file goes in the tool's base, and a profile home reaches it only
// through the base entry that holds it (hooks.json, extensions) being in
// the shared list that home uses: its profile's own, else the tool's.
func unsharedHookHomes(cfg *Config) []string {
	var out []string
	for _, u := range unsharedHookTools(cfg) {
		out = append(out, u[1])
	}
	return out
}

// unsharedHookTools is unsharedHookHomes with each line's tool: {tool, line}.
func unsharedHookTools(cfg *Config) [][2]string {
	var out [][2]string
	for _, w := range []struct {
		tool, entry string
		on          bool
	}{{"codex", "hooks.json", cfg.writesHooks("codex")}, {"pi", "extensions", cfg.writesHooks("pi")}} {
		t, ok := cfg.Tools[w.tool]
		if !w.on || !ok {
			continue
		}
		for _, prof := range cfg.profileNames() {
			h := cfg.Profiles[prof][w.tool]
			items, own := cfg.sharedItems(prof, w.tool)
			if h == "" || slices.Contains(items, w.entry) {
				continue
			}
			list := fmt.Sprintf("[tools.%s] shared", w.tool)
			if own {
				list = fmt.Sprintf("[profiles.%s] %s shared", prof, w.tool)
			}
			out = append(out, [2]string{w.tool, fmt.Sprintf("[profiles.%s] %s home %s never sees %s: add %q to %s", prof, w.tool, tilde(h), tilde(filepath.Join(t.Base, w.entry)), w.entry, list)})
		}
	}
	return out
}

// reportUnshared prints each unshared home and returns the exit status: 1
// when a home misses a file [hooks] opts into. A home that misses only the
// context hook is a warning, so a config without [hooks] keeps exiting 0.
func reportUnshared(cfg *Config) int {
	code := 0
	for _, u := range unsharedHookTools(cfg) {
		m := u[1]
		if cfg.optedIn(u[0]) {
			fmt.Fprintf(os.Stderr, "kennel: %s\n", m)
			code = 1
		} else {
			fmt.Fprintf(os.Stderr, "kennel: warning: %s, so sessions there get no context text\n", m)
		}
	}
	return code
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}
