package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const routeConfig = "[tools.codex]\nbase = \"~/.codex\"\nshared = []\n[profiles.personal]\n[profiles.work]\nclaude = \"~/.claude-work\"\ncodex = \"~/.codex-work\"\n"

// route <profile> with no end is permanent, a bare last word is an end time,
// a path is read only right after the profile, and the path / is every folder
// with no route of its own.
func TestRouteAssignEnds(t *testing.T) {
	h, cfg, err := shareSandbox(t, routeConfig)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(routesPath(), []byte("~/Work personal\n"), 0o644)
	if _, code := quiet(t, func() int { return cmdRoute(cfg, []string{"work", "/"}) }); code != 0 {
		t.Fatal("route work / failed")
	}
	lines, _ := readRoutes()
	if last := lines[len(lines)-1]; last.format() != "/ work" {
		t.Errorf("no end wrote %q, want the permanent row `/ work`", last.format())
	}
	if got := resolve(cfg, lines, filepath.Join(h, "elsewhere"))["claude"]; got != "work" {
		t.Errorf("an unrouted folder got %q, want the default work", got)
	}
	if got := resolve(cfg, lines, filepath.Join(h, "Work", "x"))["claude"]; got != "personal" {
		t.Errorf("~/Work/x got %q, want its own route personal", got)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })
	if _, code := quiet(t, func() int { return cmdRoute(cfg, []string{"personal", "~/Work/y", "claude", "3h"}) }); code != 0 {
		t.Fatal("route personal ~/Work/y claude 3h failed")
	}
	lines, _ = readRoutes()
	if got, want := lines[len(lines)-1].format(), "~/Work/y personal:claude 2026-12-03T15:00:00Z"; got != want {
		t.Errorf("a timed tool route wrote %q, want %q", got, want)
	}
	for _, args := range [][]string{{"work", "--until", "3h"}, {"work", "3h", "claude"}, {"work", "claude", "~/x"}, {"work", "~/x", "/y"}, {"work", "eow"}, {"nobody"}} {
		if _, code := quiet(t, func() int { return cmdRoute(cfg, args) }); code == 0 {
			t.Errorf("route %q succeeded; want a refusal", args)
		}
	}
}

// A directory holds one assignment per tool: a new one replaces what it names,
// leaves the other tools where they were, and one naming no tool replaces the
// whole directory.
func TestRouteReplacesPerTool(t *testing.T) {
	h, cfg, err := shareSandbox(t, routeConfig)
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(h, "Work")
	os.MkdirAll(work, 0o755)
	t.Chdir(work)
	rows := func() string {
		lines, _ := readRoutes()
		var out []string
		for _, l := range lines {
			if l.isRoute() {
				out = append(out, l.path+" "+l.profile+":"+strings.Join(l.effectiveTools(cfg), ","))
			}
		}
		return strings.Join(out, "; ")
	}
	route := func(args ...string) string {
		out, code := quiet(t, func() int { return cmdRoute(cfg, args) })
		if code != 0 {
			t.Fatalf("route %v exited %d: %s", args, code, out)
		}
		return out
	}
	route("work", "./")
	out := route("personal", "./", "claude")
	if got, want := rows(), "~/Work personal:claude; ~/Work work:codex"; got != want && got != "~/Work work:codex; ~/Work personal:claude" {
		t.Errorf("after a one-tool route rows are %q", got)
	}
	for _, want := range []string{"Replaced: ~/Work work:claude", "Added: ~/Work personal:claude"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	route("work", "./")
	if got := rows(); got != "~/Work work:claude,codex" {
		t.Errorf("a route naming no tool left %q, want one row for every tool", got)
	}
}

// route --clear removes every row on that one directory and nothing above or
// below it; in a directory with no row of its own it removes nothing and names
// the parent that gives the profile.
func TestRouteClear(t *testing.T) {
	h, cfg, err := shareSandbox(t, routeConfig)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(routesPath(), []byte("~/Work work\n~/Work/sub personal:claude\n~/Work/sub work:codex\n"), 0o644)
	sub := filepath.Join(h, "Work", "sub", "deep")
	os.MkdirAll(sub, 0o755)

	errOut, code := capture(t, &os.Stderr, func() int { return cmdRoute(cfg, []string{"--clear", sub}) })
	if code != 1 || !strings.Contains(errOut, "kennel route --clear ~/Work/sub") && !strings.Contains(errOut, "kennel route --clear "+filepath.Join(h, "Work", "sub")) {
		t.Fatalf("clear in a directory with no row: exit %d, stderr %q; want exit 1 naming the parent", code, errOut)
	}
	if lines, _ := readRoutes(); len(lines) != 3 {
		t.Fatalf("a refused clear changed the rows: %d left", len(lines))
	}
	out, code := quiet(t, func() int { return cmdRoute(cfg, []string{"--clear", filepath.Join(h, "Work", "sub")}) })
	if code != 0 || !strings.Contains(out, "Cleared: ~/Work/sub personal:claude") || !strings.Contains(out, "Cleared: ~/Work/sub work:codex") {
		t.Fatalf("clear exit %d:\n%s", code, out)
	}
	lines, _ := readRoutes()
	if len(lines) != 1 || lines[0].format() != "~/Work work" {
		t.Fatalf("rows after clear: %v, want only ~/Work work", lines)
	}
	if _, code := quiet(t, func() int { return cmdRoute(cfg, []string{"--clear", filepath.Join(h, "Elsewhere")}) }); code == 0 {
		t.Error("clear on an unrouted folder with no parent route succeeded")
	}
}

// Bare route shows what this directory gets and the row that gives it; --all
// lists every assignment.
func TestRouteShowAndAll(t *testing.T) {
	h, cfg, err := shareSandbox(t, routeConfig)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(routesPath(), []byte("~/Work work\n"), 0o644)
	os.MkdirAll(filepath.Join(h, "Work", "x"), 0o755)
	t.Chdir(filepath.Join(h, "Work", "x"))
	out, code := quiet(t, func() int { return cmdRoute(cfg, nil) })
	if code != 0 || !strings.Contains(out, "profile\twork") || !strings.Contains(out, "route\t~/Work → work (permanent)") {
		t.Errorf("bare route exit %d:\n%s", code, out)
	}
	out, _ = quiet(t, func() int { return cmdRoute(cfg, []string{"--all"}) })
	if strings.Count(out, "→ work (claude)\n") != 1 || strings.Count(out, "→ work (codex)\n") != 1 || strings.Contains(out, "→ work\n") {
		t.Errorf("route --all for a row naming no tool, want a claude and a codex line:\n%s", out)
	}

	os.WriteFile(routesPath(), []byte("~/Work work:claude,gone\n~/Old nobody:codex 2000-01-01\n"), 0o644)
	out, _ = quiet(t, func() int { return cmdRoute(cfg, []string{"--all"}) })
	for _, want := range []string{
		"→ work (claude)\n",
		"→ work (gone) [IGNORED for gone — no such tool]\n",
		"→ nobody (codex) [IGNORED — no such profile] [EXPIRED ",
	} {
		if strings.Count(out, want) != 1 {
			t.Errorf("route --all lacks one %q:\n%s", want, out)
		}
	}
}

// A perTool row with no tools configured still prints.
func TestPerToolNoTools(t *testing.T) {
	got := perTool(&Config{}, routeLine{path: "~/x", profile: "work"})
	if len(got) != 1 || got[0].format() != "~/x work" {
		t.Errorf("perTool with no tools = %v", got)
	}
}
