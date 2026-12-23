package main

import (
	"bytes"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// tomlArray is one array of strings found in config.toml's text, so share add
// and rm can change it without re-encoding the file: BurntSushi/toml drops
// comments and key order on encode. open and close are the offsets of [ and ].
type tomlArray struct {
	src         []byte
	open, close int
	elems       []tomlElem
}

// tomlElem is one string in the array: its value and the offsets of its
// quoted text.
type tomlElem struct {
	value      string
	start, end int
}

// findShareArray locates `key = [...]` inside the [shares.<name>] table.
// It reads only that layout; a share written as an inline table or with
// dotted keys is an error that asks for a hand edit.
func findShareArray(src []byte, name, key string) (*tomlArray, error) {
	start, end, err := findShareLine(src, name, key)
	if err != nil {
		return nil, err
	}
	i := start + bytes.IndexByte(src[start:end], '=') + 1
	for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
		i++
	}
	if i >= len(src) || src[i] != '[' {
		return nil, fmt.Errorf("[shares.%s] %s is not an array of strings; edit it by hand", name, key)
	}
	return scanArray(src, i, name, key)
}

// findShareLine returns the offsets of the line holding `key = ` inside the
// [shares.<name>] table, its newline included.
func findShareLine(src []byte, name, key string) (start, end int, err error) {
	lines := bytes.SplitAfter(src, []byte("\n"))
	off, inTable := 0, false
	for _, line := range lines {
		start := off
		off += len(line)
		t := strings.TrimSpace(stripComment(string(line)))
		if strings.HasPrefix(t, "[") && !inTable {
			h := strings.Join(strings.Fields(t), "")
			inTable = h == "[shares."+name+"]" || h == `[shares."`+name+`"]`
			continue
		}
		if !inTable {
			continue
		}
		if strings.HasPrefix(t, "[") {
			break
		}
		rest, ok := strings.CutPrefix(t, key)
		if ok && strings.HasPrefix(strings.TrimLeft(rest, " \t"), "=") {
			return start, off, nil
		}
	}
	return 0, 0, fmt.Errorf("no `%s = [...]` line in [shares.%s]; edit it by hand", key, name)
}

// insertShareArray returns src with a new line `key = ["v"]` right after the
// [shares.<name>] table's `after = ` line, indented like it.
func insertShareArray(src []byte, name, after, key, v string) ([]byte, error) {
	start, end, err := findShareLine(src, name, after)
	if err != nil {
		return nil, err
	}
	line := src[start:end]
	indent := line[:len(line)-len(bytes.TrimLeft(line, " \t"))]
	add := string(indent) + key + " = [" + strconv.Quote(v) + "]\n"
	if !bytes.HasSuffix(line, []byte("\n")) {
		add = "\n" + strings.TrimSuffix(add, "\n")
	}
	out := append([]byte{}, src[:end]...)
	out = append(out, add...)
	return append(out, src[end:]...), nil
}

// scanArray reads the strings, commas and comments of the array that opens
// at src[open].
func scanArray(src []byte, open int, name, key string) (*tomlArray, error) {
	a := &tomlArray{src: src, open: open}
	bad := fmt.Errorf("[shares.%s] %s is not a plain array of strings; edit it by hand", name, key)
	for i := open + 1; i < len(src); i++ {
		switch c := src[i]; c {
		case ' ', '\t', '\r', '\n', ',':
		case '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case ']':
			a.close = i
			return a, nil
		case '"', '\'':
			j := i + 1
			for j < len(src) && src[j] != c && src[j] != '\n' {
				if c == '"' && src[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(src) || src[j] != c {
				return nil, bad
			}
			raw := string(src[i : j+1])
			v := raw[1 : len(raw)-1]
			if c == '"' {
				var err error
				if v, err = strconv.Unquote(raw); err != nil {
					return nil, bad
				}
			}
			a.elems = append(a.elems, tomlElem{value: v, start: i, end: j + 1})
			i = j
		default:
			return nil, bad
		}
	}
	return nil, bad
}

// stripComment drops a # comment outside quotes from one line.
func stripComment(line string) string {
	var q byte
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case q == 0 && c == '#':
			return line[:i]
		case q == 0 && (c == '"' || c == '\''):
			q = c
		case q == '"' && c == '\\':
			i++
		case c == q:
			q = 0
		}
	}
	return line
}

func (a *tomlArray) multiline() bool {
	return bytes.IndexByte(a.src[a.open:a.close], '\n') >= 0
}

// splice returns src with src[from:to] replaced by s.
func (a *tomlArray) splice(from, to int, s string) []byte {
	out := append([]byte{}, a.src[:from]...)
	out = append(out, s...)
	return append(out, a.src[to:]...)
}

// appended returns the file text with v added as the array's last string,
// in the layout the array already has: same line, or a new line indented
// like the last one.
func (a *tomlArray) appended(v string) []byte {
	q := strconv.Quote(v)
	if len(a.elems) == 0 {
		return a.splice(a.close, a.close, q)
	}
	last := a.elems[len(a.elems)-1]
	if !a.multiline() {
		return a.splice(last.end, last.end, ", "+q)
	}
	lineStart := bytes.LastIndexByte(a.src[:last.start], '\n') + 1
	line := a.src[lineStart:last.start]
	indent := line[:len(line)-len(bytes.TrimLeft(line, " \t"))]
	eol := last.end + bytes.IndexByte(a.src[last.end:], '\n')
	if eol < last.end || eol > a.close {
		// the last string shares its line with the closing ]
		return a.splice(last.end, last.end, ",\n"+string(indent)+q)
	}
	text := a.src[last.end:eol]
	comma := ""
	if !bytes.HasPrefix(bytes.TrimLeft(text, " \t"), []byte(",")) {
		comma = ","
	}
	out := a.splice(last.end, last.end, comma)
	at := eol + len(comma)
	return append(out[:at:at], append([]byte("\n"+string(indent)+q+","), out[at:]...)...)
}

// removed returns the file text without the array's i-th string. A string on
// a line of its own goes with its whole line, comment included; one sharing a
// line goes with one neighbouring comma.
func (a *tomlArray) removed(i int) []byte {
	e := a.elems[i]
	after := e.end
	for after < a.close && (a.src[after] == ' ' || a.src[after] == '\t') {
		after++
	}
	hasComma := after < a.close && a.src[after] == ','
	if hasComma {
		after++
	}
	lineStart := bytes.LastIndexByte(a.src[:e.start], '\n') + 1
	eol := after + bytes.IndexByte(a.src[after:], '\n')
	if eol >= after && eol < a.close &&
		len(bytes.TrimSpace(a.src[lineStart:e.start])) == 0 &&
		len(bytes.TrimSpace(stripCommentBytes(a.src[after:eol]))) == 0 {
		return a.splice(lineStart, eol+1, "")
	}
	if hasComma {
		for after < a.close && a.src[after] == ' ' {
			after++
		}
		return a.splice(e.start, after, "")
	}
	from := e.start
	if i > 0 {
		from = a.elems[i-1].end
	}
	return a.splice(from, e.end, "")
}

func stripCommentBytes(b []byte) []byte { return []byte(stripComment(string(b))) }

// setCopied returns src with the [copied] entry for path set to value.
func setCopied(src []byte, path, value string) ([]byte, error) {
	return setTableEntry(src, "copied", path, strconv.Quote(path), value)
}

// setVaultHome returns src with [vault] home set to value.
func setVaultHome(src []byte, value string) ([]byte, error) {
	return setTableEntry(src, "vault", "home", "home", value)
}

// setTableEntry returns src with the [table] entry for key set to value: an
// existing entry's value replaced in its line, key and comment kept; else a
// new `keyText = value` line after the table's last entry; else a new [table]
// at the end of the file. Every other line stays as it was. Keys compare
// after ~ expansion, so "~/x" and its absolute path are one key.
func setTableEntry(src []byte, table, key, keyText, value string) ([]byte, error) {
	q := strconv.Quote(value)
	nl := "\n"
	if bytes.Contains(src, []byte("\r\n")) {
		nl = "\r\n"
	}
	lines := bytes.SplitAfter(src, []byte("\n"))
	off, in, root, at := 0, false, true, -1
	for _, l := range lines {
		start := off
		off += len(l)
		raw := strings.TrimSuffix(strings.TrimSuffix(string(l), "\n"), "\r")
		t := strings.TrimSpace(stripComment(raw))
		if strings.HasPrefix(t, "[") {
			root = false
			if in {
				break
			}
			h := strings.Join(strings.Fields(t), "")
			if strings.HasPrefix(h, "["+table+".") || strings.HasPrefix(h, "[["+table) {
				return nil, fmt.Errorf("%s: kennel edits %s only as a [%s] table of key = \"value\" lines; edit it by hand", t, table, table)
			}
			if in = h == "["+table+"]"; in {
				at = off
			}
			continue
		}
		if rest, ok := strings.CutPrefix(t, table); root && ok && (rest == "" || strings.ContainsAny(rest[:1], " \t.=")) {
			return nil, fmt.Errorf("%s: kennel edits %s only as a [%s] table of key = \"value\" lines; edit it by hand", t, table, table)
		}
		if !in || t == "" {
			continue
		}
		k, n, ok := tomlKey(t)
		if !ok {
			return nil, fmt.Errorf("[%s] holds a line kennel cannot read (%s); edit it by hand", table, t)
		}
		at = off
		if expand(k) != expand(key) {
			continue
		}
		lead := len(raw) - len(strings.TrimLeft(raw, " \t"))
		line := raw[:lead+n] + " " + q
		if c := strings.TrimSpace(raw[len(stripComment(raw)):]); c != "" {
			line += " " + c
		}
		return append(append(append([]byte{}, src[:start]...), line+string(l[len(raw):])...), src[off:]...), nil
	}
	entry := keyText + " = " + q + nl
	if at < 0 {
		out := append([]byte{}, src...)
		if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
			out = append(out, nl...)
		}
		if len(out) > 0 {
			out = append(out, nl...)
		}
		return append(out, "["+table+"]"+nl+entry...), nil
	}
	if at > 0 && src[at-1] != '\n' {
		entry = nl + strings.TrimSuffix(entry, nl)
	}
	out := append([]byte{}, src[:at]...)
	out = append(out, entry...)
	return append(out, src[at:]...), nil
}

// tomlKey reads the key at the start of a key/value line: a basic or literal
// quoted string, or a bare key. n is the length up to and including the =.
func tomlKey(t string) (key string, n int, ok bool) {
	switch {
	case strings.HasPrefix(t, `"`):
		j := 1
		for j < len(t) && t[j] != '"' {
			if t[j] == '\\' {
				j++
			}
			j++
		}
		if j >= len(t) {
			return "", 0, false
		}
		k, err := strconv.Unquote(t[:j+1])
		if err != nil {
			return "", 0, false
		}
		key, n = k, j+1
	case strings.HasPrefix(t, "'"):
		j := strings.IndexByte(t[1:], '\'')
		if j < 0 {
			return "", 0, false
		}
		key, n = t[1:j+1], j+2
	default:
		n = strings.IndexFunc(t, func(r rune) bool {
			return !(r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
		})
		if n <= 0 {
			return "", 0, false
		}
		key = t[:n]
	}
	rest := strings.TrimLeft(t[n:], " \t")
	if !strings.HasPrefix(rest, "=") {
		return "", 0, false
	}
	return key, len(t) - len(rest) + 1, true
}

// setRootKey returns src with the top-level key set to value, or removed when
// value is "": an existing line's value replaced, key and comment kept; else a
// new line after the last top-level key, before the first table. Every other
// line stays as it was. The result is decoded again, and an edit that changed
// anything but key is an error.
func setRootKey(src []byte, key, value string) ([]byte, error) {
	nl := "\n"
	if bytes.Contains(src, []byte("\r\n")) {
		nl = "\r\n"
	}
	var out []byte
	at, done := -1, false
	lines := bytes.SplitAfter(src, []byte("\n"))
	for i, off := 0, 0; i < len(lines); i++ {
		l, start := lines[i], off
		off += len(l)
		raw := strings.TrimSuffix(strings.TrimSuffix(string(l), "\n"), "\r")
		t := strings.TrimSpace(stripComment(raw))
		if strings.HasPrefix(t, "[") {
			if at < 0 {
				at = start
			}
			break
		}
		k, n, ok := tomlKey(t)
		if !ok {
			continue
		}
		// An array or string can run over more lines: take lines until the
		// value decodes on its own.
		for i+1 < len(lines) {
			if _, err := toml.Decode(string(src[start:off]), &map[string]any{}); err == nil {
				break
			}
			i++
			off += len(lines[i])
		}
		at = off
		if k != key {
			continue
		}
		rest := src[off:]
		if value == "" {
			out = append(append([]byte{}, src[:start]...), rest...)
		} else {
			lead := len(raw) - len(strings.TrimLeft(raw, " \t"))
			line := raw[:lead+n] + " " + strconv.Quote(value)
			if c := strings.TrimSpace(raw[len(stripComment(raw)):]); c != "" {
				line += " " + c
			}
			out = append(append(append([]byte{}, src[:start]...), line+string(l[len(raw):])...), rest...)
		}
		done = true
		break
	}
	switch {
	case done:
	case value == "":
		return src, nil
	default:
		if at < 0 {
			at = len(src)
		}
		entry := key + " = " + strconv.Quote(value) + nl
		if at > 0 && src[at-1] != '\n' {
			entry = nl + strings.TrimSuffix(entry, nl)
		}
		out = append(append(append([]byte{}, src[:at]...), entry...), src[at:]...)
	}
	before, after := map[string]any{}, map[string]any{}
	if _, err := toml.Decode(string(src), &before); err != nil {
		return nil, err
	}
	if _, err := toml.Decode(string(out), &after); err != nil {
		return nil, fmt.Errorf("setting %s would break the file (%v); edit it by hand", key, err)
	}
	if value == "" {
		delete(before, key)
	} else {
		before[key] = value
	}
	if !reflect.DeepEqual(before, after) {
		return nil, fmt.Errorf("kennel cannot set %s in this file's layout; edit it by hand", key)
	}
	return out, nil
}
