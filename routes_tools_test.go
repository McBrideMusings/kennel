package main

import (
	"testing"
	"time"
)

// Rows with tools and a timestamp read back exactly as written, and a row
// whose only tool is unknown routes nothing rather than every tool.
func TestRouteLineTools(t *testing.T) {
	for _, raw := range []string{"~/my docs work:codex,pi 2026-11-21T19:30:00Z", "~/a work 2026-11-21", "~/b personal:claude"} {
		if l := parseRouteLine(raw, 1); l.bad != "" || l.format() != raw {
			t.Errorf("parseRouteLine(%q) = %q, bad %q", raw, l.format(), l.bad)
		}
	}
	if l := parseRouteLine("~/a work:", 1); l.bad == "" {
		t.Error("a row with an empty tool list read without complaint")
	}
	l := parseRouteLine("~/a work 2026-11-21", 1)
	if !l.expired(time.Date(2026, 11, 22, 0, 0, 0, 0, time.Local)) || l.expired(time.Date(2026, 11, 21, 23, 59, 0, 0, time.Local)) {
		t.Error("a last-day row must last through that day and no further")
	}
	cfg := &Config{Profiles: map[string]map[string]string{"work": {}}, Tools: map[string]*Tool{"claude": {}, "codex": {}}}
	if got := resolveMatch(cfg, []routeLine{parseRouteLine("/ work:cladue", 1)}, "/x", "claude", "codex"); len(got) != 0 {
		t.Errorf("a row naming only an unknown tool routed %v", got)
	}
}
