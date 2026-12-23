package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// Every element has a known support and a reason in every harness, and the
// elements the vault, setup and harness show deal in all have a row.
func TestCompatTableComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range compat {
		if seen[r.Element] {
			t.Errorf("element %q listed twice", r.Element)
		}
		seen[r.Element] = true
		for _, h := range harnessNames {
			c, ok := r.cell(h)
			if !ok {
				t.Fatalf("%s: no cell for %s", r.Element, h)
			}
			if !slices.Contains([]Support{Links, Generates, Syncs, ReadsOnly, Unsupported}, c.Support) {
				t.Errorf("%s in %s: unknown support %q", r.Element, h, c.Support)
			}
			if strings.TrimSpace(c.Reason) == "" {
				t.Errorf("%s in %s: %s with no reason", r.Element, h, c.Support)
			}
		}
	}
	for _, el := range []string{"skill", "snippet", "hook", "statusline", "guidance", "permissions", "mcp", "kennel-skill"} {
		if !seen[el] {
			t.Errorf("no compat row for %s", el)
		}
	}
	for _, rel := range []string{"skills/a", "snippets/a.md", "hooks/a", "statuslines/a"} {
		if !seen[vaultKind(rel)] {
			t.Errorf("vault item %s has no compat row (kind %q)", rel, vaultKind(rel))
		}
	}
}

func TestRequireSupport(t *testing.T) {
	if err := requireSupport("skill", "pi", Links); err != nil {
		t.Errorf("skill in pi: %v", err)
	}
	err := requireSupport("statusline", "codex", Links)
	if err == nil || !strings.HasPrefix(err.Error(), "statusline in codex: unsupported: ") {
		t.Errorf("statusline in codex: %v; want the unsupported cell and its reason", err)
	}
	if err := requireSupport("hook", "claude", Links); err != nil {
		t.Errorf("hook in claude: %v", err)
	}
	if err := requireSupport("hook", "codex", Links); err == nil || !strings.HasPrefix(err.Error(), "hook in codex: generates: ") {
		t.Errorf("hook in codex: %v; want the generates cell and its reason", err)
	}
	if err := requireSupport("skill", "gemini", Links); err == nil {
		t.Error("an unknown harness passed")
	}
}

// kennel compat prints one row per element with each harness's support, and
// --json carries the same cells.
func TestCmdCompat(t *testing.T) {
	out, code := quiet(t, func() int { return run([]string{"harness", "compat"}) })
	if code != 0 {
		t.Fatalf("compat exited %d", code)
	}
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "ELEMENT") || !strings.Contains(lines[0], "PI") {
		t.Fatalf("header: %q", lines[0])
	}
	for _, r := range compat {
		if !strings.Contains(out, "\n"+r.Element+" ") || !strings.Contains(out, r.Pi.Reason) {
			t.Errorf("text output lacks %s's row or reason:\n%s", r.Element, out)
		}
	}
	js, code := quiet(t, func() int { return run([]string{"harness", "compat", "--json"}) })
	var got []compatRow
	if code != 0 || json.Unmarshal([]byte(js), &got) != nil || !slices.Equal(got, compat) {
		t.Fatalf("compat --json: exit %d, %s", code, js)
	}
	if _, code := capture(t, &os.Stderr, func() int { return run([]string{"harness", "compat", "x"}) }); code != 1 {
		t.Errorf("compat x exited %d, want 1", code)
	}
}
