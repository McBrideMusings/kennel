package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A folder routed to a profile gets the variables its [env] table names, and nothing else from the file;
// leaving for a profile without them unsets exactly what kennel exported.
func TestProfileEnvExportsAndUnsets(t *testing.T) {
	h, cfg, err := shareSandbox(t, "[profiles.work]\nclaude = \"~/.claude-work\"\n[profiles.personal]\n[env.work]\nfile = \"~/work.env\"\nvars = [\"CF_TOKEN\", \"TEAM\", \"ABSENT\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(h, "work.env"), []byte("# c\nexport CF_TOKEN=\"tok en\"\nTEAM=ABC\nOTHER=secret\n"), 0o600)
	routed := map[string]string{"claude": "work"}

	out, _ := quiet(t, func() int { envLines(cfg, routed, false); return 0 })
	for _, want := range []string{"export CF_TOKEN='tok en'", "export TEAM='ABC'", "export KENNEL_ENV_VARS='CF_TOKEN TEAM'"} {
		if !strings.Contains(out, want) {
			t.Errorf("work env missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "OTHER") || strings.Contains(out, "secret") || strings.Contains(out, "ABSENT") {
		t.Errorf("work env leaked a name the table does not list or the file lacks:\n%s", out)
	}

	t.Setenv("KENNEL_ENV_VARS", "CF_TOKEN TEAM")
	out, _ = quiet(t, func() int { envLines(cfg, map[string]string{"claude": "personal"}, false); return 0 })
	for _, want := range []string{"unset CF_TOKEN", "unset TEAM", "unset KENNEL_ENV_VARS"} {
		if !strings.Contains(out, want) {
			t.Errorf("personal env missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(envSummary(cfg, routed), "CF_TOKEN (missing") || !strings.Contains(envSummary(cfg, routed), "ABSENT (missing from ~/work.env)") {
		t.Errorf("summary = %q", envSummary(cfg, routed))
	}
}

func TestProfileEnvRejectsUnknownProfileAndBadName(t *testing.T) {
	_, _, err := shareSandbox(t, "[profiles.work]\n[env.nope]\nfile = \"~/x\"\nvars = [\"A\"]\n[env.work]\nfile = \"~/x\"\nvars = [\"bad name\"]\n")
	if err == nil || !strings.Contains(err.Error(), "[env.nope]") || !strings.Contains(err.Error(), "bad name") {
		t.Fatalf("err = %v", err)
	}
}
