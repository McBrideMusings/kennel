package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func doctorOut(t *testing.T) (string, int) {
	t.Helper()
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return quiet(t, func() int {
		_, code := capture(t, &os.Stderr, func() int { return cmdDoctor(cfg, nil) })
		return code
	})
}

func TestVaultReportsLinksToRemovedItems(t *testing.T) {
	w := newJoinWorld(t)
	w.seed()

	hb := w.on("b")
	w.config("b", vaultConfig)
	w.run(0, "join", w.bare)
	w.run(0, "install", "grill-me", "claude")
	// A link made by hand with a relative target, to an item that stays.
	skills := filepath.Join(hb, ".claude", "skills")
	if err := os.Symlink("../../.local/share/kennel/vault/skills/same", filepath.Join(skills, "same")); err != nil {
		t.Fatal(err)
	}

	// Machine a removes grill-me, which b links, and guard.sh, which b never linked.
	ha := w.on("a")
	os.Remove(filepath.Join(ha, "src", "grill-me"))
	os.Remove(filepath.Join(ha, "src", "guard.sh"))
	w.run(0, "rm", "grill-me")
	w.run(0, "rm", "hooks/guard.sh")
	w.run(0, "sync")

	// Case 1: b's next vault command syncs, and the sync names the dangling link.
	w.on("b")
	out := w.run(0, "ls")
	link := "~/.claude/skills/grill-me"
	want := link + " links to skills/grill-me, which the vault no longer holds; `kennel vault unlink " + link + "` keeps a copy, `rm " + link + "` drops the link"
	if !strings.Contains(out, want) {
		t.Fatalf("sync after home removed grill-me said:\n%s", out)
	}
	if strings.Contains(out, "same links to") || strings.Contains(out, "guard.sh links to") {
		t.Fatalf("sync flagged a link to a present item or an item nothing links:\n%s", out)
	}
	if again := w.run(0, "sync"); strings.Contains(again, "links to") {
		t.Fatalf("a later sync repeated the warning:\n%s", again)
	}

	// Case 3: status lists it without the network.
	w.config("b", vaultConfig+"\n[vault]\nhome = \""+filepath.Join(w.root, "missing.git")+"\"\n")
	if st := w.run(0, "status"); !strings.Contains(st, "dangling "+want) {
		t.Fatalf("status offline:\n%s", st)
	}
	var st vaultState
	if err := json.Unmarshal([]byte(w.run(0, "status", "--json")), &st); err != nil || len(st.Dangling) != 1 || st.Dangling[0].Item != "skills/grill-me" {
		t.Fatalf("status --json dangling = %+v, %v", st.Dangling, err)
	}

	// Case 2: doctor fails the line and names the unlink that keeps a copy.
	text, code := doctorOut(t)
	if code != 1 || !strings.Contains(text, "FAIL  "+want) {
		t.Fatalf("doctor exited %d:\n%s", code, text)
	}

	// The fix doctor names copies the item as it was before home removed it.
	w.run(0, "unlink", filepath.Join(skills, "grill-me"))
	if b, _ := os.ReadFile(filepath.Join(skills, "grill-me", "SKILL.md")); string(b) != "home's grill-me\n" {
		t.Fatalf("unlinked copy = %q", b)
	}
	if text, _ := doctorOut(t); strings.Contains(text, "no longer holds") {
		t.Fatalf("doctor still lists the link after unlink:\n%s", text)
	}
}

func TestDoctorVaultSection(t *testing.T) {
	h := vaultSandbox(t)
	t.Setenv("KENNEL_HARNESS", "")
	os.MkdirAll(filepath.Join(h, ".cfg"), 0o755)
	os.MkdirAll(filepath.Join(h, ".claude"), 0o755)
	os.WriteFile(filepath.Join(h, ".cfg", "config.toml"), []byte(vaultConfig), 0o644)

	text, _ := doctorOut(t)
	if !strings.Contains(text, "Vault\n      (no vault yet at ~/.local/share/kennel/vault)\n") {
		t.Fatalf("doctor before any vault:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(h, ".local", "share", "kennel")); err == nil {
		t.Fatal("doctor created the vault")
	}

	src := filepath.Join(h, "src", "x")
	put(t, filepath.Join(src, "SKILL.md"), "x\n", 0o644)
	if out, code := vaultRun(t, "add", src); code != 0 {
		t.Fatalf("vault add: %s", out)
	}
	vdir := filepath.Join(h, ".local", "share", "kennel", "vault")
	put(t, filepath.Join(vdir, ".conflicts", "mac", "skills", "x", "SKILL.md.1"), "mine\n", 0o644)
	text, code := doctorOut(t)
	for _, want := range []string{
		"ok    no [vault] home: this vault never syncs\n",
		"FAIL  conflict copy ~/.local/share/kennel/vault/.conflicts/mac/skills/x/SKILL.md.1 is this machine's side of skills/x/SKILL.md; keep what you want in ~/.local/share/kennel/vault/skills/x/SKILL.md, then delete the copy\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("doctor lacks %q:\n%s", want, text)
		}
	}
	if code != 1 {
		t.Fatalf("doctor with a conflict copy exited %d", code)
	}
}

func TestParseCopyOriginKinds(t *testing.T) {
	for _, item := range []string{"skills/x", "snippets/x.md", "hooks/x.sh", "statuslines/x.sh"} {
		if o, ok := parseCopyOrigin("vault:" + item + "@abc123"); !ok || o.Item != item {
			t.Errorf("vault:%s@abc123 = %+v, %v", item, o, ok)
		}
	}
	for _, bad := range []string{"vault:.conflicts/x@abc123", "vault:skills/@abc123", "vault:hooks/x.sh@xyz"} {
		if _, ok := parseCopyOrigin(bad); ok {
			t.Errorf("%s parsed", bad)
		}
	}
}

func TestLinkedItemRelativeThroughSymlinkedFolder(t *testing.T) {
	h := vaultSandbox(t)
	src := filepath.Join(h, "src", "x")
	put(t, filepath.Join(src, "SKILL.md"), "x\n", 0o644)
	if out, code := vaultRun(t, "add", src); code != 0 {
		t.Fatalf("vault add: %s", out)
	}
	v := vaultAt()
	// real/a/b holds the link; alias is a symlink to real/a/b at another depth,
	// so the relative target resolves only from the real folder.
	real := filepath.Join(h, "real", "a", "b")
	os.MkdirAll(real, 0o755)
	os.Symlink(real, filepath.Join(h, "alias"))
	rel, _ := filepath.Rel(real, filepath.Join(v.dir, "skills", "x"))
	os.Symlink(rel, filepath.Join(real, "x"))
	item, dangling, ok := v.linkedItem(filepath.Join(h, "alias", "x"))
	if !ok || item != "skills/x" || dangling {
		t.Fatalf("linkedItem through the alias = %q %v %v", item, dangling, ok)
	}
}
