package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A wrong anniversary keeps a route on a spent account or drops it a day
// early, so this pins the month-end clamp and the roll forward.
func TestNextMonthly(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ anchor, want string }{
		{"2024-10-24T14:37:40Z", "2026-12-24T14:37:40Z"},
		{"2026-05-14T15:45:22Z", "2026-12-14T15:45:22Z"},
		{"2026-11-20T20:59:13Z", "2026-12-20T20:59:13Z"},
		{"2026-12-03T11:00:00Z", "2027-01-03T11:00:00Z"}, // today, already passed
		{"2026-12-03T13:00:00Z", "2026-12-03T13:00:00Z"}, // today, still ahead
		{"2027-03-01T00:00:00Z", "2027-03-01T00:00:00Z"}, // an end date in the future stands
	} {
		a, _ := time.Parse(time.RFC3339, c.anchor)
		if got := nextMonthly(a, now).Format(time.RFC3339); got != c.want {
			t.Errorf("nextMonthly(%s) = %s, want %s", c.anchor, got, c.want)
		}
	}
	jan31, _ := time.Parse(time.RFC3339, "2026-01-31T09:00:00Z")
	if got := nextMonthly(jan31, time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)).Format(time.RFC3339); got != "2027-02-28T09:00:00Z" {
		t.Errorf("Jan 31 anchor in February = %s, want 2027-02-28T09:00:00Z", got)
	}
}

func codexAuth(t *testing.T, dir, payload string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	tok := "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".sig"
	if payload == "" {
		tok = "not-a-jwt"
	}
	os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"tokens":{"id_token":"`+tok+`"}}`), 0o600)
}

// ownSources checks there is one Added line per tool, naming its own login file
// under claude and codex and no other tool's.
func ownSources(t *testing.T, out, claude, codex string) {
	t.Helper()
	files := map[string]string{"claude": claude, "codex": codex}
	for tool, other := range map[string]string{"claude": "codex", "codex": "claude"} {
		var got []string
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "Added: ") && strings.Contains(line, ":"+tool+" ") {
				got = append(got, line)
			}
		}
		if len(got) != 1 || !strings.Contains(got[0], tool+"'s billing date from "+files[tool]) || strings.Contains(got[0], other+"'s") {
			t.Errorf("%s: want one Added line naming only its own date source:\n%s", tool, out)
		}
	}
}

// --until billing reads the date of the account each tool leaves, writes one
// row per distinct moment, and refuses, writing nothing, when a login file
// cannot give a date.
func TestUseUntilBilling(t *testing.T) {
	h, cfg, err := shareSandbox(t, "[tools.codex]\nbase = \"~/.codex\"\nshared = []\n[profiles.personal]\n[profiles.work]\nclaude = \"~/.claude-work\"\ncodex = \"~/.codex-work\"\n")
	if err != nil {
		t.Fatal(err)
	}
	clock = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { clock = time.Now })
	repo := filepath.Join(h, "repo")
	os.MkdirAll(repo, 0o755)
	t.Chdir(repo)
	os.WriteFile(filepath.Join(h, ".claude.json"), []byte(`{"oauthAccount":{"subscriptionCreatedAt":"2024-10-24T14:37:40.968660Z"}}`), 0o600)
	codexAuth(t, filepath.Join(h, ".codex"), `{"https://api.openai.com/auth":{"chatgpt_subscription_active_until":"2026-11-20T20:59:13+00:00"}}`)

	out, code := quiet(t, func() int { return cmdUse(cfg, []string{"work", "--until", "billing"}) })
	if code != 0 {
		t.Fatalf("use work --until billing exited %d: %s", code, out)
	}
	lines, _ := readRoutes()
	var rows []string
	for _, l := range lines {
		if l.isRoute() {
			rows = append(rows, l.format())
		}
	}
	want := "~/repo work:claude 2026-12-24T14:37:40Z|~/repo work:codex 2026-12-20T20:59:13Z"
	if got := strings.Join(rows, "|"); got != want {
		t.Errorf("rows = %s\nwant %s", got, want)
	}
	ownSources(t, out, "~/.claude.json", "~/.codex/auth.json")

	// The default now leaves work, so work's files give the date; when both
	// agree, one row routes every tool.
	os.WriteFile(routesPath(), []byte("/ work\n"), 0o644)
	os.MkdirAll(filepath.Join(h, ".claude-work"), 0o755)
	os.WriteFile(filepath.Join(h, ".claude-work", ".claude.json"), []byte(`{"oauthAccount":{"subscriptionCreatedAt":"2026-05-14T15:45:22Z"}}`), 0o600)
	codexAuth(t, filepath.Join(h, ".codex-work"), `{"https://api.openai.com/auth":{"chatgpt_subscription_active_until":"2026-10-14T15:45:22Z"}}`)
	if out, code := quiet(t, func() int { return cmdDefault(cfg, []string{"personal", "--until", "billing"}) }); code != 0 {
		t.Fatalf("default personal --until billing exited %d: %s", code, out)
	} else {
		ownSources(t, out, "~/.claude-work/.claude.json", "~/.codex-work/auth.json")
	}
	lines, _ = readRoutes()
	if got := lines[len(lines)-1].format(); got != "/ personal 2026-12-14T15:45:22Z" {
		t.Errorf("default row = %s, want / personal 2026-12-14T15:45:22Z", got)
	}

	// Each unreadable login of the profile being left (personal, base homes)
	// refuses and leaves the routes file as it was.
	before, _ := os.ReadFile(routesPath())
	for name, setup := range map[string]func(){
		"no file":   func() { os.Remove(filepath.Join(h, ".claude.json")) },
		"bad json":  func() { os.WriteFile(filepath.Join(h, ".claude.json"), []byte("{"), 0o600) },
		"not a jwt": func() { codexAuth(t, filepath.Join(h, ".codex"), "") },
		"no claim":  func() { codexAuth(t, filepath.Join(h, ".codex"), `{"sub":"x"}`) },
		"bad time": func() {
			codexAuth(t, filepath.Join(h, ".codex"), `{"https://api.openai.com/auth":{"chatgpt_subscription_active_until":"soon"}}`)
		},
		"payload junk": func() { codexAuth(t, filepath.Join(h, ".codex"), `[`) },
	} {
		setup()
		tool := "codex"
		if strings.HasPrefix(name, "no file") || strings.HasPrefix(name, "bad json") {
			tool = "claude"
		}
		if _, code := quiet(t, func() int { return cmdDefault(cfg, []string{"work", tool, "--until", "billing"}) }); code == 0 {
			t.Errorf("%s: default work %s --until billing succeeded, want a refusal", name, tool)
		}
		if after, _ := os.ReadFile(routesPath()); string(after) != string(before) {
			t.Errorf("%s: a refused billing route changed the routes file", name)
		}
	}
}

// A tool with no billing file is refused by name rather than routed on a
// guess.
func TestBillingUnknownTool(t *testing.T) {
	_, cfg, err := shareSandbox(t, "[tools.pi]\nbase = \"~/.pi/agent\"\nshared = []\n[profiles.work]\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := nextBilling(cfg, "pi", "work", time.Now()); err == nil || !strings.Contains(err.Error(), "pi keeps no billing date") {
		t.Errorf("pi billing error = %v", err)
	}
}

// default writes the / row that every folder falls back to, a longer route
// still wins, and an end time typed without --until is refused with the
// flag form.
func TestDefaultAndUntilHint(t *testing.T) {
	h, cfg, err := shareSandbox(t, "[profiles.personal]\n[profiles.work]\nclaude = \"~/.claude-work\"\n")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(routesPath(), []byte("~/Work personal\n"), 0o644)
	if _, code := quiet(t, func() int { return cmdDefault(cfg, []string{"work"}) }); code != 0 {
		t.Fatal("default work failed")
	}
	lines, _ := readRoutes()
	last := lines[len(lines)-1]
	exp, _ := expiryTime(last.expires)
	if last.path != "/" || last.profile != "work" || time.Until(exp).Round(time.Hour) != 24*time.Hour {
		t.Errorf("default row %q, want / work for 1d", last.format())
	}
	if got := resolve(cfg, lines, filepath.Join(h, "elsewhere"))["claude"]; got != "work" {
		t.Errorf("an unrouted folder got %q, want the default work", got)
	}
	if got := resolve(cfg, lines, filepath.Join(h, "Work", "x"))["claude"]; got != "personal" {
		t.Errorf("~/Work/x got %q, want its own route personal", got)
	}
	if out, _ := quiet(t, func() int { return cmdDefault(cfg, nil) }); !strings.Contains(out, "claude   work (until ") {
		t.Errorf("bare default printed:\n%s", out)
	}
	for _, args := range [][]string{{"work", "3h"}, {"work", "billing"}, {"work", "until", "billing"}} {
		errOut, code := capture(t, &os.Stderr, func() int { return cmdUse(cfg, args) })
		if code == 0 || !strings.Contains(errOut, "--until") {
			t.Errorf("use %v: exit %d, stderr %q; want a refusal naming --until", args, code, errOut)
		}
	}
	for _, args := range [][]string{{"work", "--until", "1d", "--permanent"}, {"work", "--permanent", "--until="}, {"work", "--until", ""}} {
		if _, code := quiet(t, func() int { return cmdUse(cfg, args) }); code == 0 {
			t.Errorf("use %q succeeded; want a refusal", args)
		}
	}
}
