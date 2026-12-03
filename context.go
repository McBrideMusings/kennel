package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A context is the runtime environment an agent session starts in: a
// terminal host, multiplexer or wrapper such as Rex or Wheel. Each one has a
// detect command, run through /bin/sh -c, whose exit status 0 means the
// session is inside it, and the text kennel's SessionStart hook injects when
// it is. Every matching context injects its own text.

//go:embed contexts/rex.md
var rexContextText string

// AgentContext is one [contexts.<name>] entry merged over its built-in.
type AgentContext struct {
	Name    string
	Detect  string
	Text    string // inline text; File is read instead when set
	File    string // absolute path
	BuiltIn bool
}

// rawContext is a [contexts.<name>] table; a key left out keeps the
// built-in's value.
type rawContext struct {
	Detect *string `toml:"detect"`
	Text   *string `toml:"text"`
	File   *string `toml:"file"`
}

// builtinContexts ship in the binary. Rex sets TERM_PROGRAM=rex and REX_BLOCK
// in its panes; a Wheel pane gets WHEEL_PANE, a Wheelhouse agent WH_RUN.
func builtinContexts() map[string]*AgentContext {
	return map[string]*AgentContext{
		"rex": {Name: "rex", BuiltIn: true, Text: rexContextText,
			Detect: `[ "$TERM_PROGRAM" = rex ] || [ -n "$REX_BLOCK" ]`},
		"wheel": {Name: "wheel", BuiltIn: true,
			Detect: `[ -n "$WHEEL_PANE" ] || [ -n "$WH_RUN" ]`},
	}
}

// buildContexts merges the config's [contexts] over the built-ins.
func buildContexts(raw map[string]rawContext) (map[string]*AgentContext, []string) {
	out := builtinContexts()
	var problems []string
	for name, rc := range raw {
		c, ok := out[name]
		if !ok {
			c = &AgentContext{Name: name}
			out[name] = c
		}
		if rc.Detect != nil {
			c.Detect = *rc.Detect
		}
		if rc.Text != nil && rc.File != nil {
			problems = append(problems, fmt.Sprintf("[contexts.%s] sets both text and file; keep one", name))
		}
		if rc.Text != nil {
			c.Text, c.File = *rc.Text, ""
		}
		if rc.File != nil {
			f := expand(*rc.File)
			if !filepath.IsAbs(f) {
				f = filepath.Join(configDir(), f)
			}
			c.File, c.Text = f, ""
		}
		if strings.TrimSpace(c.Detect) == "" {
			problems = append(problems, fmt.Sprintf("[contexts.%s] needs `detect`, a shell command that exits 0 inside it", name))
		}
	}
	return out, problems
}

func (c *Config) contextNames() []string {
	names := make([]string, 0, len(c.Contexts))
	for n := range c.Contexts {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// injects reports whether a context has anything to inject; one with no
// text and no file is never detected.
func (a *AgentContext) injects() bool { return a.File != "" || strings.TrimSpace(a.Text) != "" }

// hasContextText reports whether any context injects text, which is when
// setup writes the session-start hook into each harness.
func (c *Config) hasContextText() bool {
	for _, a := range c.Contexts {
		if a.injects() {
			return true
		}
	}
	return false
}

// contextText is the text a context injects now.
func (a *AgentContext) contextText() (string, error) {
	if a.File == "" {
		return strings.TrimSpace(a.Text), nil
	}
	b, err := os.ReadFile(a.File)
	return strings.TrimSpace(string(b)), err
}

// contextBudget is how long every detection together may take; sessions
// start often, so a detection still running then counts as no match.
const contextBudget = 2 * time.Second

type detection struct {
	Name    string
	Matched bool
	Problem string // timed out, or could not start
}

// detectContexts runs every injecting context's detect command at once, each
// in its own process group, and kills what is left at the budget.
func detectContexts(cfg *Config, budget time.Duration) []detection {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	var names []string
	for _, n := range cfg.contextNames() {
		if cfg.Contexts[n].injects() {
			names = append(names, n)
		}
	}
	out := make([]detection, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func(i int, a *AgentContext) {
			defer wg.Done()
			d := detection{Name: a.Name}
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", a.Detect)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, io.Discard, io.Discard
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			cmd.WaitDelay = 100 * time.Millisecond
			err := cmd.Run()
			switch {
			case ctx.Err() != nil && err != nil:
				d.Problem = fmt.Sprintf("detect ran past %s", budget)
			case err == nil:
				d.Matched = true
			default:
				if _, ok := err.(*exec.ExitError); !ok {
					d.Problem = err.Error()
				}
			}
			out[i] = d
		}(i, cfg.Contexts[n])
	}
	wg.Wait()
	return out
}

// contextInjection joins the texts of every matching context, in name order.
func contextInjection(cfg *Config, ds []detection) (string, []string) {
	var parts, problems []string
	for _, d := range ds {
		if d.Problem != "" {
			problems = append(problems, d.Name+": "+d.Problem)
		}
		if !d.Matched {
			continue
		}
		t, err := cfg.Contexts[d.Name].contextText()
		if err != nil {
			problems = append(problems, d.Name+": "+err.Error())
			continue
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n"), problems
}

const contextUsage = "usage: kennel context [list] | kennel context rex-place [BLOCK] [--json]"

// cmdContext is `kennel context [list]`, each context and whether this
// shell is inside it. `kennel context hook` is the older name of `kennel
// hook context`, which hook files setup wrote before still run.
func cmdContext(args []string) int {
	if len(args) > 0 && args[0] == "rex-place" {
		return cmdRexPlace(args[1:])
	}
	if len(args) > 1 || (len(args) == 1 && args[0] != "list" && args[0] != "ls" && args[0] != "hook") {
		return failf(contextUsage)
	}
	if len(args) == 1 && args[0] == "hook" {
		return contextHook()
	}
	cfg, err := loadConfig()
	if err != nil {
		return failf("%v", err)
	}
	found := map[string]detection{}
	for _, d := range detectContexts(cfg, contextBudget) {
		found[d.Name] = d
	}
	for _, n := range cfg.contextNames() {
		a := cfg.Contexts[n]
		state := "no text, not checked"
		if d, ok := found[n]; ok {
			state = map[bool]string{true: "matches here", false: "no match here"}[d.Matched]
			if d.Problem != "" {
				state = d.Problem
			}
		}
		src := "text"
		switch {
		case a.File != "":
			src = tilde(a.File)
		case !a.injects():
			src = "-"
		}
		origin := "config"
		if a.BuiltIn {
			origin = "built-in"
		}
		fmt.Printf("%-10s %-20s %-24s %-8s %s\n", n, state, src, origin, a.Detect)
	}
	return 0
}

// contextHook prints Claude's SessionStart answer carrying every matching
// context's text, or nothing. It always exits 0: a broken config or a slow
// detection never stops a session from starting; it goes to stderr.
func contextHook() int {
	io.Copy(io.Discard, os.Stdin)
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "kennel context: %v\n", err)
		return 0
	}
	text, problems := contextInjection(cfg, detectContexts(cfg, contextBudget))
	for _, p := range problems {
		fmt.Fprintf(os.Stderr, "kennel context: %s\n", p)
	}
	if text == "" {
		return 0
	}
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":     "SessionStart",
		"additionalContext": text,
	}})
	fmt.Println(string(b))
	return 0
}
