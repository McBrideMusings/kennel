package main

import (
	"strings"
	"testing"
	"time"
)

// A row naming no tools must still print a line for each tool, on every command
// that changes routes.
func TestRouteChangesPrintPerTool(t *testing.T) {
	_, cfg, err := shareSandbox(t, "[tools.codex]\nbase = \"~/.codex\"\nshared = []\n[profiles.work]\n")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })
	step := func(prefix string, args ...string) {
		t.Helper()
		out, code := quiet(t, func() int {
			if args[0] == "use" {
				return cmdUse(cfg, args[1:])
			}
			return cmdRoute(cfg, args)
		})
		if code != 0 {
			t.Fatalf("route %v exited %d: %s", args, code, out)
		}
		for _, tool := range cfg.toolNames() {
			if !strings.Contains(out, prefix+": ~/x work:"+tool+" ") {
				t.Errorf("route %v: no %q line for %s:\n%s", args, prefix, tool, out)
			}
		}
	}
	step("Added", "use", "work", "~/x")
	step("Replaced", "use", "work", "~/x")
	step("Removed", "rm", "~/x")
	step("Added", "use", "work", "~/x")
	now = now.AddDate(0, 0, 2)
	step("dropped expired route", "prune")
}

// With no tools configured the row itself still prints.
func TestPerToolNoTools(t *testing.T) {
	got := perTool(&Config{}, routeLine{path: "~/x", profile: "work"})
	if len(got) != 1 || got[0].format() != "~/x work" {
		t.Errorf("perTool with no tools = %v", got)
	}
}
