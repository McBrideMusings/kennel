package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.starlark.net/syntax"
)

// Permission rules travel between machines in the vault. The base home of
// each harness has one vault file, permissions/<harness>.json, and a profile
// home holding its own settings has permissions/<harness>-<profile>.json; this
// machine records the set it last synced in permissions-synced.json beside the
// vault. A sync then tells a rule added or removed here from one another
// machine added or removed: it sends this machine's changes to the vault, takes
// everything else from the vault, and writes the result into the harness's own
// file. Only the rules travel; every other setting in those files stays here.

// permSet is one home's rules: named lists of rules and named settings. A key
// absent from a set read from a home means the home has no file for it, which
// says nothing about the rules; an empty list means the file holds none.
type permSet struct {
	Lists    map[string][]string
	Settings map[string]string
}

func newPermSet() permSet {
	return permSet{Lists: map[string][]string{}, Settings: map[string]string{}}
}

// permFile is a file a sync writes and what it holds now.
type permFile struct {
	Path      string
	Cur, Want []byte
}

// permKind is the rule lists and settings one harness has.
type permKind struct {
	harness  string
	lists    []string
	settings []string
}

var permKinds = []permKind{
	{harness: "claude", lists: []string{"allow", "ask", "deny"}},
	{harness: "codex", lists: []string{"rules"}, settings: []string{"approval_policy", "sandbox_mode"}},
}

// permTarget is one home whose rules sync: a harness's base home (profile
// ""), or a profile's that holds its own file. A path is "" when the home
// links that file from the base.
type permTarget struct {
	permKind
	profile string
	conf    string // settings.json or config.toml
	rules   string // Codex's default.rules
}

// key names the target's vault file and its entry in the record.
func (t permTarget) key() string {
	if t.profile == "" {
		return t.harness
	}
	return t.harness + "-" + t.profile
}

func (t permTarget) vaultRel() string { return "permissions/" + t.key() + ".json" }

func (t permTarget) label() string { return hookUnit{profile: t.profile}.label(t.harness) }

// permTargets lists the homes on this machine whose rules sync. A profile's
// file counts as its own when its config does not share it and it is no link:
// a link still waiting for doctor --fix is the base's file.
func permTargets(cfg *Config) []permTarget {
	var out []permTarget
	for _, k := range permKinds {
		base := toolBase(cfg, k.harness)
		seen := map[string]bool{base: true}
		if isDir(base) {
			t := permTarget{permKind: k}
			t.setPaths(base, true, true)
			out = append(out, t)
		}
		for _, prof := range cfg.profileNames() {
			h := cfg.Profiles[prof][k.harness]
			if h == "" || seen[h] || !isDir(h) {
				continue
			}
			seen[h] = true
			shared, _ := cfg.sharedItems(prof, k.harness)
			owns := func(entry string) bool {
				return !slices.Contains(shared, entry) && !kindDirLinked(filepath.Join(h, entry))
			}
			t := permTarget{permKind: k, profile: prof}
			if k.harness == "claude" {
				t.setPaths(h, owns("settings.json"), false)
			} else {
				t.setPaths(h, owns("config.toml"), owns("rules"))
			}
			if t.conf != "" || t.rules != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func (t *permTarget) setPaths(home string, conf, rules bool) {
	switch {
	case t.harness == "claude" && conf:
		t.conf = claudeSettingsIn(home)
	case t.harness == "codex":
		if conf {
			t.conf = filepath.Join(home, "config.toml")
		}
		if rules {
			t.rules = filepath.Join(home, "rules", "default.rules")
		}
	}
}

func (t permTarget) read() (permSet, error) {
	if t.harness == "claude" {
		return readClaudePerms(t.conf)
	}
	return readCodexPerms(t)
}

func (t permTarget) render(want permSet) ([]permFile, error) {
	if t.harness == "claude" {
		return renderClaudePerms(t.conf, want)
	}
	return renderCodexPerms(t, want)
}

// mergeRules is the shared set after a sync: the vault's rules without those
// this machine removed since its last sync, plus those it added.
func mergeRules(base, local, vault []string) []string {
	b, l := map[string]bool{}, map[string]bool{}
	for _, r := range base {
		b[r] = true
	}
	for _, r := range local {
		l[r] = true
	}
	out := map[string]bool{}
	for _, r := range vault {
		if !b[r] || l[r] {
			out[r] = true
		}
	}
	for _, r := range local {
		if !b[r] {
			out[r] = true
		}
	}
	keys := make([]string, 0, len(out))
	for r := range out {
		keys = append(keys, r)
	}
	sort.Strings(keys)
	return keys
}

// mergeSetting is a setting's shared value: this machine's when it changed
// here since the last sync, else the vault's. A machine that never synced
// takes the vault's value, so joining never overwrites the fleet's choice.
func mergeSetting(base, local, vault string, synced bool) string {
	if local != base && (synced || vault == "") {
		return local
	}
	return vault
}

// merge is the shared set after a sync. A key local lacks takes the vault's
// value whatever base says: a file that is gone removed no rule.
func (k permKind) merge(base, local, vault permSet) permSet {
	out := newPermSet()
	for _, n := range k.lists {
		b := base.Lists[n]
		if _, ok := local.Lists[n]; !ok {
			b = nil
		}
		out.Lists[n] = mergeRules(b, local.Lists[n], vault.Lists[n])
	}
	for _, n := range k.settings {
		l, ok := local.Settings[n]
		b, synced := base.Settings[n]
		if ok {
			out.Settings[n] = mergeSetting(b, l, vault.Settings[n], synced)
		} else {
			out.Settings[n] = vault.Settings[n]
		}
	}
	return out
}

// mergeVaultFile merges two machines' versions of one vault file that both
// changed, from their last common version (nil when each made its own), so
// neither machine's rules are taken for removed ones.
func mergeVaultFile(rel string, base, ours, theirs []byte) ([]byte, bool) {
	key, ok := strings.CutPrefix(strings.TrimSuffix(rel, ".json"), "permissions/")
	if !ok {
		return nil, false
	}
	for _, k := range permKinds {
		if key != k.harness && !strings.HasPrefix(key, k.harness+"-") {
			continue
		}
		b := permSet{}
		o, err1 := k.decode(ours)
		t, err2 := k.decode(theirs)
		var err3 error
		if base != nil {
			if b, err3 = k.decode(base); err3 == nil {
				k.fillSettings(b)
			}
		}
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, false
		}
		k.fillSettings(o)
		for _, n := range k.lists {
			if o.Lists[n] == nil {
				o.Lists[n] = []string{}
			}
		}
		return k.encode(k.merge(b, o, t)), true
	}
	return nil, false
}

// fillSettings gives every setting s leaves out its value, "": a vault file
// omits an unset one.
func (k permKind) fillSettings(s permSet) {
	for _, n := range k.settings {
		if _, ok := s.Settings[n]; !ok {
			s.Settings[n] = ""
		}
	}
}

// encode writes s as the vault file's JSON: every list, sorted, and each
// setting that has a value.
func (k permKind) encode(s permSet) []byte {
	obj := map[string]any{}
	for _, n := range k.lists {
		rules := append([]string{}, s.Lists[n]...)
		sort.Strings(rules)
		obj[n] = rules
	}
	for _, n := range k.settings {
		if v := s.Settings[n]; v != "" {
			obj[n] = v
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(obj)
	return buf.Bytes()
}

// encodeRecord writes the part of s the target's own files hold, an unset
// setting as "", so a file the target gains later is read as never synced.
func (t permTarget) encodeRecord(s permSet) []byte {
	obj := map[string]any{}
	if t.harness == "claude" || t.rules != "" {
		for _, n := range t.lists {
			obj[n] = append([]string{}, s.Lists[n]...)
		}
	}
	if t.conf != "" {
		for _, n := range t.settings {
			obj[n] = s.Settings[n]
		}
	}
	b, _ := marshalRaw(obj)
	return b
}

// decode reads a vault file or record entry; a key the harness does not
// have is an error, so a typo never drops a rule silently.
func (k permKind) decode(data []byte) (permSet, error) {
	s := newPermSet()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return s, err
	}
	for key, raw := range obj {
		switch {
		case slices.Contains(k.lists, key):
			var rules []string
			if err := json.Unmarshal(raw, &rules); err != nil {
				return s, fmt.Errorf("%s: %v", key, err)
			}
			s.Lists[key] = rules
		case slices.Contains(k.settings, key):
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return s, fmt.Errorf("%s: %v", key, err)
			}
			s.Settings[key] = v
		default:
			return s, fmt.Errorf("%q is not a %s permission key (%s)", key, k.harness, strings.Join(append(append([]string{}, k.lists...), k.settings...), ", "))
		}
	}
	return s, nil
}

// absPath finds an absolute path in a rule: a slash that starts a word.
var absPath = regexp.MustCompile(`(^|[\s("'=,<>\[])/`)

// staysHere reports whether a rule, in its shared spelling, names an absolute
// path. Paths differ by machine, so such a rule never enters the vault. The
// test reads only the rule's text, so every machine gives the same answer.
func staysHere(rule string) bool { return absPath.MatchString(rule) }

// shareable drops the rules that stay on their machine.
func (s permSet) shareable() permSet {
	for n, rules := range s.Lists {
		s.Lists[n] = slices.DeleteFunc(rules, staysHere)
	}
	return s
}

// keepRules is a file's rules after a sync, in the file's order and spelling:
// those want holds or that stay here, then want's others. key is a
// rule's shared spelling.
func keepRules(have, want []string, key func(string) string) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range have {
		k := key(r)
		if !seen[k] && (slices.Contains(want, k) || staysHere(k)) {
			out = append(out, r)
		}
		seen[k] = true
	}
	for _, r := range want {
		if !seen[r] {
			out = append(out, r)
		}
	}
	return out
}

// ---- Claude ----

// homeRule writes a rule's absolute path under this home from ~, the form
// Claude reads on every machine: Edit(//home/me/work/**) is Edit(~/work/**).
func homeRule(r string) string {
	abs := "(/" + home()
	i := strings.Index(r, abs)
	if i < 0 {
		return r
	}
	rest := r[i+len(abs):]
	if rest != "" && rest[0] != '/' && rest[0] != ')' {
		return r // a sibling folder such as /home/me2
	}
	return r[:i] + "(~" + rest
}

// claudeRules is settings.json's rule lists as written; ok is false when the
// file does not exist.
func claudeRules(path string) (lists map[string][]string, ok bool, err error) {
	var f struct {
		Permissions struct{ Allow, Ask, Deny []string } `json:"permissions"`
	}
	ok, err = readJSON(path, &f)
	return map[string][]string{"allow": f.Permissions.Allow, "ask": f.Permissions.Ask, "deny": f.Permissions.Deny}, ok, err
}

func readClaudePerms(path string) (permSet, error) {
	s := newPermSet()
	lists, ok, err := claudeRules(path)
	if err != nil || !ok {
		return s, err
	}
	for n, rules := range lists {
		s.Lists[n] = []string{}
		for _, r := range rules {
			s.Lists[n] = append(s.Lists[n], homeRule(r))
		}
	}
	return s, nil
}

func renderClaudePerms(path string, want permSet) ([]permFile, error) {
	cur, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	have, _, err := claudeRules(path)
	if err != nil {
		return nil, err
	}
	lists := map[string][]string{}
	for n, rules := range have {
		lists[n] = keepRules(rules, want.Lists[n], homeRule)
	}
	out, err := settingsWithPermissions(cur, lists)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", tilde(path), err)
	}
	return []permFile{{Path: path, Cur: cur, Want: out}}, nil
}

// settingsWithPermissions sets settings.json's permissions allow, ask and
// deny to lists, keeping every other key, permissions' defaultMode and
// additionalDirectories included, in its place. An empty list removes its
// key.
func settingsWithPermissions(current []byte, lists map[string][]string) ([]byte, error) {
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
	perm := map[string]json.RawMessage{}
	raw, had := top["permissions"]
	var pkeys []string
	if had {
		if err := json.Unmarshal(raw, &perm); err != nil {
			return nil, fmt.Errorf("permissions: %v", err)
		}
		if pkeys, err = objectKeys(src, "permissions"); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{"allow", "ask", "deny"} {
		_, present := perm[d]
		switch {
		case len(lists[d]) > 0:
			perm[d], _ = marshalRaw(lists[d])
			if !present {
				pkeys = append(pkeys, d)
			}
		case present:
			delete(perm, d)
			pkeys = slices.DeleteFunc(pkeys, func(k string) bool { return k == d })
		}
	}
	if !had && len(pkeys) == 0 {
		return current, nil
	}
	if !had {
		keys = append(keys, "permissions")
	}
	var obj bytes.Buffer
	obj.WriteByte('{')
	for i, k := range pkeys {
		if i > 0 {
			obj.WriteByte(',')
		}
		kb, _ := marshalRaw(k)
		obj.Write(kb)
		obj.WriteByte(':')
		obj.Write(perm[k])
	}
	obj.WriteByte('}')
	top["permissions"] = obj.Bytes()
	return orderedJSON(current, src, keys, top)
}

// ---- Codex ----

// Codex adds a rule to default.rules when you approve a command for good; it
// is the one rules file that syncs. Other .rules files stay here.

const codexRulesHeader = "# Codex adds a rule here when you approve a command for good. kennel keeps\n# this file in step with the vault's permissions/codex.json on every machine.\n"

// codexSettings is config.toml's synced settings, an unset one as "". One
// written as a table, such as a granular approval_policy, is left out: it
// stays on this machine.
func codexSettings(t permTarget) (map[string]string, bool, error) {
	var raw map[string]any
	ok, err := readTOML(t.conf, &raw)
	out := map[string]string{}
	for _, k := range t.settings {
		if v, set := raw[k]; !set {
			out[k] = ""
		} else if text, isText := v.(string); isText {
			out[k] = text
		}
	}
	return out, ok, err
}

func readCodexPerms(t permTarget) (permSet, error) {
	s := newPermSet()
	if t.conf != "" {
		c, ok, err := codexSettings(t)
		if err != nil {
			return s, err
		}
		if ok {
			s.Settings = c
		}
	}
	if t.rules != "" {
		src, err := os.ReadFile(t.rules)
		if errors.Is(err, fs.ErrNotExist) {
			return s, nil
		} else if err != nil {
			return s, err
		}
		rules, err := codexRuleTexts(t.rules, src)
		if err != nil {
			return s, err
		}
		s.Lists["rules"] = rules
	}
	return s, nil
}

// codexRuleTexts is each rule in a .rules file's bytes in its canonical line.
func codexRuleTexts(path string, src []byte) ([]string, error) {
	if src == nil {
		src = []byte{} // codexRuleCalls reads the file for nil
	}
	calls, err := codexRuleCalls(path, src)
	out := []string{}
	for _, c := range calls {
		if c.Words != nil {
			out = append(out, c.Text)
		}
	}
	return out, err
}

func renderCodexPerms(t permTarget, want permSet) ([]permFile, error) {
	var out []permFile
	if t.conf != "" {
		cur, err := os.ReadFile(t.conf)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		have, _, err := codexSettings(t)
		if err != nil {
			return nil, err
		}
		next := cur
		for _, k := range t.settings {
			if _, ok := have[k]; !ok {
				continue
			}
			if next, err = setRootKey(next, k, want.Settings[k]); err != nil {
				return nil, fmt.Errorf("%s: %v", tilde(t.conf), err)
			}
		}
		out = append(out, permFile{Path: t.conf, Cur: cur, Want: next})
	}
	if t.rules != "" {
		cur, err := os.ReadFile(t.rules)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		next, err := codexRulesWith(t.rules, cur, want.Lists["rules"])
		if err != nil {
			return nil, err
		}
		out = append(out, permFile{Path: t.rules, Cur: cur, Want: next})
	}
	return out, nil
}

// codexLocalTexts is each call in a .rules file's bytes that never syncs.
func codexLocalTexts(path string, src []byte) ([]string, error) {
	if src == nil {
		src = []byte{}
	}
	calls, err := codexRuleCalls(path, src)
	var out []string
	for _, c := range calls {
		if c.Words == nil {
			out = append(out, c.Text)
		}
	}
	return out, err
}

// codexRulesWith returns src, a .rules file, holding the rules in want and
// those that stay on this machine: every other rule's call cut out and each
// missing one added at the end. Comments and layout stay. The result is read
// again, and a file whose rules cannot be cut one by one is an error.
func codexRulesWith(path string, src []byte, want []string) ([]byte, error) {
	have, err := codexRuleTexts(path, src)
	if err != nil {
		return nil, err
	}
	same := func(s string) string { return s }
	final := keepRules(have, want, same)
	drop := func(r string) bool { return !slices.Contains(final, r) }
	out := src
	if slices.ContainsFunc(have, drop) {
		byHand := fmt.Errorf("%s: kennel cannot remove a rule from this file's layout; edit it by hand", tilde(path))
		f, err := syntax.Parse(path, src, 0)
		if err != nil {
			return nil, err
		}
		lines := bytes.SplitAfter(src, []byte("\n"))
		cut := map[int]bool{}
		n := 0
		for _, st := range f.Stmts {
			name := ""
			if e, ok := st.(*syntax.ExprStmt); ok {
				if c, ok := e.X.(*syntax.CallExpr); ok {
					if id, ok := c.Fn.(*syntax.Ident); ok {
						name = id.Name
					}
				}
			}
			switch {
			case slices.Contains(codexLocalCalls, name):
				continue
			case name != "prefix_rule" || n == len(have):
				return nil, byHand
			}
			if drop(have[n]) {
				from, to := st.Span()
				for l := from.Line; l <= to.Line; l++ {
					cut[int(l)] = true
				}
			}
			n++
		}
		out = nil
		for i, l := range lines {
			if !cut[i+1] {
				out = append(out, l...)
			}
		}
	}
	add := slices.DeleteFunc(slices.Clone(final), func(r string) bool { return slices.Contains(have, r) })
	if len(add) > 0 {
		if len(src) == 0 {
			out = []byte(codexRulesHeader)
		} else if len(out) > 0 && out[len(out)-1] != '\n' {
			out = append(slices.Clip(out), '\n')
		}
		out = append(slices.Clip(out), strings.Join(add, "\n")+"\n"...)
	}
	got, err := codexRuleTexts(path, out)
	if err != nil {
		return nil, err
	}
	// A call that stays here can share a cut line, so it is compared too.
	stayed, err := codexLocalTexts(path, src)
	if err != nil {
		return nil, err
	}
	stays, err := codexLocalTexts(path, out)
	if err != nil {
		return nil, err
	}
	sort.Strings(got)
	sort.Strings(final)
	if !slices.Equal(slices.Compact(got), slices.Compact(final)) || !slices.Equal(stayed, stays) {
		return nil, fmt.Errorf("%s: kennel cannot edit the rules in this file's layout; edit it by hand", tilde(path))
	}
	return out, nil
}

// ---- sync ----

// permRecordPath holds, per target, the set this machine last synced.
func permRecordPath() string { return filepath.Join(dataDir(), "permissions-synced.json") }

// permRecord is that file. Vault is the vault's first commit, so a record made
// with another vault is not taken for rules removed from this one.
type permRecord struct {
	Vault string                     `json:"vault"`
	Homes map[string]json.RawMessage `json:"homes"`
}

func readPermRecord() permRecord {
	var rec permRecord
	if b, err := os.ReadFile(permRecordPath()); err == nil {
		json.Unmarshal(b, &rec)
	}
	return rec
}

// origin is the vault's first commit, or "" before it has one.
func (v *vault) origin() string {
	out, err := v.git("rev-list", "--max-parents=0", "HEAD")
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return first
}

// permPlan is what one target's sync would change.
type permPlan struct {
	permTarget
	Shared            permSet
	VaultCur, VaultTo []byte
	Files             []permFile
	Sends             int // rules and settings this machine sends to the vault
	Removes           int // rules this machine takes out of the vault
	Problem           string
}

func (p permPlan) vaultChanged() bool { return !bytes.Equal(p.VaultCur, p.VaultTo) }

func (p permPlan) changedFiles() []permFile {
	var out []permFile
	for _, f := range p.Files {
		if !bytes.Equal(f.Cur, f.Want) {
			out = append(out, f)
		}
	}
	return out
}

// planPermissions works out each target's sync from its files, the vault
// copy and this machine's record. It writes nothing.
func planPermissions(cfg *Config, v *vault) []permPlan {
	rec := readPermRecord()
	if v.origin() != rec.Vault {
		rec.Homes = nil // a rebuilt or different vault: this machine never synced with it
	}
	var plans []permPlan
	for _, t := range permTargets(cfg) {
		p := permPlan{permTarget: t}
		fail := func(err error) {
			p.Problem = err.Error()
			plans = append(plans, p)
		}
		local, err := t.read()
		if err != nil {
			fail(err)
			continue
		}
		base := permSet{}
		if raw, ok := rec.Homes[t.key()]; ok {
			if base, err = t.decode(raw); err != nil {
				fail(fmt.Errorf("%s: %s: %v", tilde(permRecordPath()), t.key(), err))
				continue
			}
		}
		vault := permSet{}
		p.VaultCur, err = os.ReadFile(filepath.Join(v.dir, t.vaultRel()))
		switch {
		case err == nil:
			if vault, err = t.decode(p.VaultCur); err != nil {
				fail(fmt.Errorf("%s: %v", tilde(filepath.Join(v.dir, t.vaultRel())), err))
				continue
			}
		case !errors.Is(err, fs.ErrNotExist):
			fail(err)
			continue
		default:
			base = permSet{} // no vault file says nothing about the rules; seed it
		}
		base, local, vault = base.shareable(), local.shareable(), vault.shareable()
		p.Shared = t.merge(base, local, vault)
		p.VaultTo = t.encode(p.Shared)
		if p.VaultCur == nil && bytes.Equal(p.VaultTo, t.encode(permSet{})) {
			p.VaultTo = nil // nothing to share yet: no vault file
		}
		for _, n := range t.lists {
			p.Sends += len(slices.DeleteFunc(slices.Clone(p.Shared.Lists[n]), func(r string) bool { return slices.Contains(vault.Lists[n], r) }))
			p.Removes += len(slices.DeleteFunc(slices.Clone(vault.Lists[n]), func(r string) bool { return slices.Contains(p.Shared.Lists[n], r) }))
		}
		for _, n := range t.settings {
			if p.Shared.Settings[n] != vault.Settings[n] {
				p.Sends++
			}
		}
		if p.Files, err = t.render(p.Shared); err != nil {
			fail(err)
			continue
		}
		plans = append(plans, p)
	}
	return plans
}

// syncPermissions runs each target's plan: the vault file first, committed,
// then the home's files, then the record. It prints one line per file it
// writes to w and returns the number of homes it could not sync. A home file
// another program wrote since the plan read it is left, and the sync runs
// again with what it holds now.
func (v *vault) syncPermissions(cfg *Config, w func(string)) int {
	for try := 1; ; try++ {
		problems, stale := v.syncPermissionsOnce(cfg, w)
		if len(stale) == 0 {
			return problems
		}
		if try == 3 {
			w(fmt.Sprintf("permissions: %s kept changing; the next sync writes it", strings.Join(stale, ", ")))
			return problems + 1
		}
	}
}

// changedSince reports whether f no longer holds what the plan read.
func (f permFile) changedSince() bool {
	now, err := os.ReadFile(f.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return !bytes.Equal(now, f.Cur)
}

func (v *vault) syncPermissionsOnce(cfg *Config, w func(string)) (problems int, stale []string) {
	plans := planPermissions(cfg, v)
	var rels []string
	for _, p := range plans {
		if p.Problem != "" || !p.vaultChanged() {
			continue
		}
		if err := writeFileAtomic(filepath.Join(v.dir, p.vaultRel()), p.VaultTo); err != nil {
			w(fmt.Sprintf("%s permissions: %v", p.label(), err))
			return problems + 1, nil
		}
		rels = append(rels, p.vaultRel())
	}
	if len(rels) > 0 {
		host, _ := os.Hostname()
		committed, err := v.commitPaths("permissions: merge rules from "+host, rels...)
		if err != nil {
			w(fmt.Sprintf("permissions: %v", err))
			return problems + 1, nil
		}
		if committed && v.remote != "" {
			startSync()
		}
	}
	// A home that stopped holding its own file has no entry, so if it gets one
	// again the old set is not taken for rules removed here.
	old, rec := readPermRecord(), permRecord{Vault: v.origin(), Homes: map[string]json.RawMessage{}}
	if old.Vault != rec.Vault {
		old.Homes = nil
	}
	for _, p := range plans {
		if raw, ok := old.Homes[p.key()]; ok {
			rec.Homes[p.key()] = raw
		}
		if p.Problem != "" {
			w(fmt.Sprintf("%s permissions: %s", p.label(), p.Problem))
			problems++
			continue
		}
		if p.vaultChanged() {
			w(fmt.Sprintf("%s: sent %d change(s) to the vault's %s and removed %d rule(s) from it", p.label(), p.Sends, p.vaultRel(), p.Removes))
		}
		if i := slices.IndexFunc(p.Files, permFile.changedSince); i >= 0 {
			stale = append(stale, tilde(p.Files[i].Path))
			continue
		}
		ok := true
		for _, f := range p.changedFiles() {
			if err := writeAtomic(f.Path, f.Want); err != nil {
				w(fmt.Sprintf("%s permissions: %v", p.label(), err))
				problems++
				ok = false
				break
			}
			logf("permissions: wrote %s from %s", f.Path, p.vaultRel())
			w(fmt.Sprintf("wrote %s permissions %s from %s", p.label(), tilde(f.Path), p.vaultRel()))
		}
		if ok {
			rec.Homes[p.key()] = json.RawMessage(p.encodeRecord(p.Shared))
		}
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	b = append(b, '\n')
	if cur, _ := os.ReadFile(permRecordPath()); bytes.Equal(cur, b) {
		return problems, stale
	}
	if err := writeFileAtomic(permRecordPath(), b); err != nil {
		w(fmt.Sprintf("permissions: recording the synced rules: %v", err))
		problems++
	}
	return problems, stale
}

// permissionsAfterSync merges the rules after a sync or doctor --fix. It
// runs only with a [vault] home: with none, there is no machine to share
// rules with.
func (v *vault) permissionsAfterSync(cfg *Config, w func(string)) int {
	if v.remote == "" {
		return 0
	}
	return v.syncPermissions(cfg, w)
}

// doctorPermissions is doctor's Permissions section: read-only.
func doctorPermissions(cfg *Config, r *doctorReport) {
	remote, err := vaultRemote()
	switch {
	case err != nil:
		r.note(false, "%v", err)
		return
	case remote == "":
		r.info("no [vault] home; permission rules stay on this machine")
		return
	}
	plans := planPermissions(cfg, vaultAt())
	if len(plans) == 0 {
		r.info("no Claude or Codex home on this machine")
	}
	for _, p := range plans {
		h := p.label()
		switch {
		case p.Problem != "":
			r.note(false, "%s: %s", h, p.Problem)
		case p.vaultChanged() && p.Sends > 0:
			r.note(false, "%s: %d rule(s) here are not in the vault's %s yet; run `kennel doctor --fix`", h, p.Sends, p.vaultRel())
		case p.vaultChanged():
			r.note(false, "%s: %d rule(s) removed here are still in the vault's %s; run `kennel doctor --fix`", h, p.Removes, p.vaultRel())
		case len(p.changedFiles()) > 0:
			r.note(false, "%s: %s is out of date with the vault's %s; run `kennel doctor --fix`", h, tilde(p.changedFiles()[0].Path), p.vaultRel())
		default:
			n := 0
			for _, l := range p.Shared.Lists {
				n += len(l)
			}
			r.note(true, "%s: %d rule(s) match the vault's %s", h, n, p.vaultRel())
		}
	}
}
