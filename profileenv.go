package main

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

// envNamesVar lists the names kennel exported from a profile's env file, so the next `kennel env` can unset
// the ones the new folder's profile does not name.
const envNamesVar = "KENNEL_ENV_VARS"

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// rawProfileEnv is an [env.<profile>] table: the variables a folder routed to the profile gets, read from one
// dotenv file. Only the names listed are exported; the rest of the file stays out of the shell.
type rawProfileEnv struct {
	File string   `toml:"file"`
	Vars []string `toml:"vars"`
}

// ProfileEnv is a validated [env.<profile>] table.
type ProfileEnv struct {
	File string // absolute
	Vars []string
}

func buildProfileEnv(raw map[string]rawProfileEnv, profiles map[string]map[string]string) (map[string]*ProfileEnv, []string) {
	out := map[string]*ProfileEnv{}
	var problems []string
	for prof, r := range raw {
		if _, ok := profiles[prof]; !ok {
			problems = append(problems, fmt.Sprintf("[env.%s] names a profile with no [profiles.%s] table", prof, prof))
			continue
		}
		if r.File == "" || len(r.Vars) == 0 {
			problems = append(problems, fmt.Sprintf("[env.%s] needs `file` (a dotenv path) and `vars` (the names to export)", prof))
			continue
		}
		e := &ProfileEnv{File: expand(r.File)}
		for _, v := range r.Vars {
			if !envName.MatchString(v) || v == envNamesVar {
				problems = append(problems, fmt.Sprintf("[env.%s] var %q is not a variable name kennel may export", prof, v))
				continue
			}
			e.Vars = append(e.Vars, v)
		}
		out[prof] = e
	}
	return out, problems
}

// readDotenv reads NAME=value and export NAME=value lines; a value in matching quotes loses them.
func readDotenv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if n := len(v); n >= 2 && (v[0] == '"' || v[0] == '\'') && v[n-1] == v[0] {
			v = v[1 : n-1]
		}
		vals[strings.TrimSpace(k)] = v
	}
	return vals, sc.Err()
}

// envProfile is the profile whose [env] table applies in a folder: the first tool's, since a route names
// a profile for every tool unless it says otherwise.
func envProfile(cfg *Config, routed map[string]string) string {
	names := cfg.toolNames()
	if len(names) == 0 {
		return ""
	}
	return routed[names[0]]
}

// envLines prints the shell lines that set the routed profile's variables and unset the ones an earlier
// folder's profile exported.
func envLines(cfg *Config, routed map[string]string, fish bool) {
	var vals map[string]string
	var want []string
	if e := cfg.Env[envProfile(cfg, routed)]; e != nil {
		vals, _ = readDotenv(e.File) // a missing file leaves its variables unset; `kennel which` shows them
		want = e.Vars
	}
	set := map[string]bool{}
	var exported []string
	for _, name := range want {
		if v, ok := vals[name]; ok {
			set[name] = true
			exported = append(exported, name)
			if fish {
				fmt.Printf("set -gx %s %s\n", name, fishQuote(v))
			} else {
				fmt.Printf("export %s=%s\n", name, shellQuote(v))
			}
		}
	}
	for _, name := range strings.Fields(os.Getenv(envNamesVar)) {
		if set[name] || !envName.MatchString(name) {
			continue
		}
		if fish {
			fmt.Printf("set -e %s\n", name)
		} else {
			fmt.Printf("unset %s\n", name)
		}
	}
	sort.Strings(exported)
	switch {
	case len(exported) > 0 && fish:
		fmt.Printf("set -gx %s %s\n", envNamesVar, fishQuote(strings.Join(exported, " ")))
	case len(exported) > 0:
		fmt.Printf("export %s=%s\n", envNamesVar, shellQuote(strings.Join(exported, " ")))
	case os.Getenv(envNamesVar) != "" && fish:
		fmt.Printf("set -e %s\n", envNamesVar)
	case os.Getenv(envNamesVar) != "":
		fmt.Printf("unset %s\n", envNamesVar)
	}
}

// envSummary says which variables a profile's table names and whether each is in its file, never a value.
func envSummary(cfg *Config, routed map[string]string) string {
	e := cfg.Env[envProfile(cfg, routed)]
	if e == nil {
		return ""
	}
	vals, err := readDotenv(e.File)
	if err != nil {
		return fmt.Sprintf("unreadable %s: %v", tilde(e.File), err)
	}
	var parts []string
	for _, name := range e.Vars {
		if _, ok := vals[name]; ok {
			parts = append(parts, name)
		} else {
			parts = append(parts, name+" (missing from "+tilde(e.File)+")")
		}
	}
	return strings.Join(parts, ", ")
}
