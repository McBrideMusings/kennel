package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// registerHook writes a settings.json entry for the hook rel into each home
// its targets reach (event and optional matcher), and removes the entry from
// every other Claude home. Only an entry whose command is that hook's own
// script path is touched.
func registerHook(cfg *Config, rel, tool string, targets []string, event, matcher string) int {
	want := map[string]bool{}
	var homes []string
	for _, t := range targets {
		for _, h := range targetHomes(cfg, t) {
			want[h] = true
			homes = append(homes, h)
		}
	}
	all := []string{installHome(cfg, defaultInstallProfile, tool)}
	for _, p := range cfg.profileNames() {
		if h := installHome(cfg, p, tool); !slices.Contains(all, h) {
			all = append(all, h)
		}
	}
	bad := 0
	for _, h := range all {
		script := filepath.Join(hooksDirIn(h), filepath.Base(rel))
		path := claudeSettingsIn(h)
		cur, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "kennel: %v\n", err)
			bad++
			continue
		}
		if !want[h] && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if kindDirLinked(path) {
			if want[h] {
				fmt.Fprintf(os.Stderr, "kennel: %s is a link into another home, so an entry there reaches every profile; give this profile its own settings.json first (kennel doctor --fix after taking it out of shared)\n", tilde(path))
				bad++
			}
			continue
		}
		next, err := settingsWithHook(cur, script, event, matcher, want[h])
		if err != nil {
			fmt.Fprintf(os.Stderr, "kennel: %s: %v\n", tilde(path), err)
			bad++
			continue
		}
		if bytes.Equal(next, cur) {
			continue
		}
		if err := os.MkdirAll(h, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "kennel: %v\n", err)
			bad++
			continue
		}
		if err := writeAtomic(path, next); err != nil {
			fmt.Fprintf(os.Stderr, "kennel: %v\n", err)
			bad++
			continue
		}
		verb := "registered"
		if !want[h] {
			verb = "unregistered"
		}
		fmt.Fprintf(confirm(), "%s %s in %s (%s)\n", verb, filepath.Base(rel), tilde(path), event)
	}
	if bad > 0 {
		return 1
	}
	return 0
}

// settingsWithHook returns settings.json with the handler running command
// under event and matcher present (add) or absent. Every other key, event and
// group keeps its place; an emptied group, and an emptied event, go.
func settingsWithHook(current []byte, command, event, matcher string, add bool) ([]byte, error) {
	src := bytes.TrimSpace(current)
	if len(src) == 0 {
		src = []byte("{}")
	}
	top := map[string]json.RawMessage{}
	if err := json.Unmarshal(src, &top); err != nil {
		return nil, err
	}
	if _, ok := top["hooks"]; !ok && !add {
		return current, nil
	}
	keys, err := objectKeys(src, "")
	if err != nil {
		return nil, err
	}
	events := map[string][]json.RawMessage{}
	var evOrder []string
	if raw, ok := top["hooks"]; ok {
		if err := json.Unmarshal(raw, &events); err != nil {
			return nil, fmt.Errorf("hooks: %v", err)
		}
		if evOrder, err = objectKeys(src, "hooks"); err != nil {
			return nil, err
		}
	} else {
		keys = append(keys, "hooks")
	}
	entry, _ := marshalRaw(map[string]any{"type": "command", "command": command})
	placed := false
	for _, ev := range evOrder {
		var groups []json.RawMessage
		for _, raw := range events[ev] {
			var g map[string]json.RawMessage
			if err := json.Unmarshal(raw, &g); err != nil {
				return nil, fmt.Errorf("hooks %s: %v", ev, err)
			}
			var hs []json.RawMessage
			if g["hooks"] != nil {
				if err := json.Unmarshal(g["hooks"], &hs); err != nil {
					return nil, fmt.Errorf("hooks %s: %v", ev, err)
				}
			}
			var gm string
			json.Unmarshal(g["matcher"], &gm)
			var keep []json.RawMessage
			touched := false
			for _, h := range hs {
				var c struct {
					Command string `json:"command"`
				}
				json.Unmarshal(h, &c)
				if c.Command == command {
					touched = true
					if add && ev == event && gm == matcher && !placed {
						placed = true
						keep = append(keep, h)
					}
					continue
				}
				keep = append(keep, h)
			}
			if add && ev == event && gm == matcher && !placed {
				keep = append(keep, entry)
				placed = true
				touched = true
			}
			if !touched || len(keep) == len(hs) {
				groups = append(groups, raw)
				continue
			}
			if len(keep) == 0 {
				continue
			}
			g["hooks"], _ = marshalRaw(keep)
			b, _ := marshalRaw(g)
			groups = append(groups, b)
		}
		if len(groups) == 0 && len(events[ev]) > 0 {
			delete(events, ev)
			continue
		}
		events[ev] = groups
	}
	if add && !placed {
		g := map[string]any{"hooks": []json.RawMessage{entry}}
		if matcher != "" {
			g["matcher"] = matcher
		}
		b, _ := marshalRaw(g)
		if !slices.Contains(evOrder, event) {
			evOrder = append(evOrder, event)
		}
		events[event] = append(events[event], b)
	}
	var hooks bytes.Buffer
	hooks.WriteByte('{')
	n := 0
	for _, ev := range evOrder {
		groups, ok := events[ev]
		if !ok {
			continue
		}
		if n > 0 {
			hooks.WriteByte(',')
		}
		n++
		k, _ := marshalRaw(ev)
		hooks.Write(k)
		hooks.WriteString(":[")
		for i, g := range groups {
			if i > 0 {
				hooks.WriteByte(',')
			}
			hooks.Write(g)
		}
		hooks.WriteByte(']')
	}
	hooks.WriteByte('}')
	top["hooks"] = hooks.Bytes()
	return orderedJSON(current, src, keys, top)
}

// unregisterHook removes rel's script entry from the settings.json of each
// home, whatever event holds it; a settings.json that is a link is left.
func unregisterHook(rel string, homes []string) {
	for _, h := range homes {
		path := claudeSettingsIn(h)
		cur, err := os.ReadFile(path)
		if err != nil || kindDirLinked(path) {
			continue
		}
		next, err := settingsWithHook(cur, filepath.Join(hooksDirIn(h), filepath.Base(rel)), "", "", false)
		if err != nil || bytes.Equal(next, cur) {
			continue
		}
		if writeAtomic(path, next) == nil {
			fmt.Fprintf(confirm(), "unregistered %s in %s\n", filepath.Base(rel), tilde(path))
		}
	}
}
