package main

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
)

// Support is what kennel does with one syncable element in one harness. The
// table below is fixed by how each harness works, so no config changes it.
type Support string

const (
	Links       Support = "links"
	Generates   Support = "generates"
	Syncs       Support = "syncs"
	ReadsOnly   Support = "reads only"
	Unsupported Support = "unsupported"
)

type Cell struct {
	Support Support `json:"support"`
	Reason  string  `json:"reason"`
}

type compatRow struct {
	Element string `json:"element"`
	Claude  Cell   `json:"claude"`
	Codex   Cell   `json:"codex"`
	Pi      Cell   `json:"pi"`
}

func (r compatRow) cell(harness string) (Cell, bool) {
	switch harness {
	case "claude":
		return r.Claude, true
	case "codex":
		return r.Codex, true
	case "pi":
		return r.Pi, true
	}
	return Cell{}, false
}

// compat is the one compatibility table: every element kennel syncs, reads
// or writes, for each harness. Commands check it before acting.
var compat = []compatRow{
	{"skill",
		Cell{Links, "vault install links it into skills/"},
		Cell{Links, "vault install links it into skills/"},
		Cell{Links, "vault install links it into skills/"}},
	{"plugin",
		Cell{Links, "vault install links the skill folder into skills/; Claude loads it as <name>@skills-dir with its hooks, commands and agents"},
		Cell{Links, "vault install links the skill folder; setup writes hooks.json entries for its tagged hook scripts when [hooks] codex = true; its commands, agents, .mcp.json and bin/ do not reach Codex"},
		Cell{Links, "vault install links the skill folder; setup writes its tagged hook scripts into extensions/kennel-hooks.ts when [hooks] pi = true; its commands, agents, .mcp.json and bin/ do not reach pi"}},
	{"snippet",
		Cell{Unsupported, "no harness loads a snippet on its own; a recipe includes it, or vault copy writes it into a project"},
		Cell{Unsupported, "no harness loads a snippet on its own; a recipe includes it, or vault copy writes it into a project"},
		Cell{Unsupported, "no harness loads a snippet on its own; a recipe includes it, or vault copy writes it into a project"}},
	{"hook",
		Cell{Links, "vault install links the script into hooks/; each machine's settings.json picks which hooks run"},
		Cell{Generates, "setup writes hooks.json entries for tagged scripts when [hooks] codex = true"},
		Cell{Generates, "setup writes extensions/kennel-hooks.ts for tagged scripts when [hooks] pi = true"}},
	{"statusline",
		Cell{Links, "vault install links the script and sets statusLine in settings.json"},
		Cell{Unsupported, "Codex's status line is built-in items in [tui] status_line; it runs no script"},
		Cell{Unsupported, "pi has no status line setting; a footer is extension code"}},
	{"guidance",
		Cell{Generates, "kennel build writes CLAUDE.md as a real file from a vault recipe in [builds]; harness show guidance lists it"},
		Cell{Generates, "kennel build writes AGENTS.md as a real file from a vault recipe in [builds]; harness show guidance lists it"},
		Cell{Generates, "kennel build writes AGENTS.md as a real file from a vault recipe in [builds]; harness show guidance lists it"}},
	{"permissions",
		Cell{Syncs, "vault sync and doctor --fix merge settings.json's allow, ask and deny rules with the vault's permissions/claude.json; every other key stays per machine"},
		Cell{Syncs, "vault sync and doctor --fix merge config.toml's approval_policy and sandbox_mode and rules/default.rules with the vault's permissions/codex.json; other .rules files stay per machine"},
		Cell{Unsupported, "pi has no permission rules"}},
	{"mcp",
		Cell{ReadsOnly, "harness show mcp lists .claude.json's and .mcp.json's servers"},
		Cell{ReadsOnly, "harness show mcp lists config.toml's servers"},
		Cell{Unsupported, "pi has no built-in MCP servers"}},
	{"kennel-skill",
		Cell{Generates, "setup writes skills/kennel/SKILL.md"},
		Cell{Generates, "setup writes skills/kennel/SKILL.md"},
		Cell{Generates, "setup writes skills/kennel/SKILL.md"}},
}

func compatCell(element, harness string) (Cell, error) {
	for _, r := range compat {
		if r.Element == element {
			if c, ok := r.cell(harness); ok {
				return c, nil
			}
			return Cell{}, fmt.Errorf("unknown harness %q (claude, codex, pi)", harness)
		}
	}
	return Cell{}, fmt.Errorf("no compat row for %q", element)
}

// requireSupport is the standard safeguard: it refuses unless the table says
// kennel does want with element in harness, naming the cell and its reason.
func requireSupport(element, harness string, want Support) error {
	c, err := compatCell(element, harness)
	if err != nil {
		return err
	}
	if c.Support != want {
		return fmt.Errorf("%s in %s: %s: %s", element, harness, c.Support, c.Reason)
	}
	return nil
}

// vaultKind is the compat element a vault item belongs to, by its folder.
func vaultKind(rel string) string {
	for prefix, kind := range map[string]string{"skills/": "skill", "snippets/": "snippet", "hooks/": "hook", "statuslines/": "statusline", "recipes/": "guidance"} {
		if strings.HasPrefix(rel, prefix) {
			return kind
		}
	}
	return ""
}

func cmdCompat(args []string) int {
	switch {
	case len(args) == 1 && args[0] == "--json":
		return printJSON(compat)
	case len(args) != 0:
		return failf("usage: kennel harness compat [--json]")
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ELEMENT\tCLAUDE\tCODEX\tPI")
	for _, r := range compat {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Element, r.Claude.Support, r.Codex.Support, r.Pi.Support)
	}
	w.Flush()
	for _, r := range compat {
		fmt.Printf("\n%s\n", r.Element)
		for _, h := range harnessNames {
			c, _ := r.cell(h)
			fmt.Printf("  %-7s%-12s%s\n", h, c.Support, c.Reason)
		}
	}
	return 0
}
