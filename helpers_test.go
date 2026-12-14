package main

import (
	"fmt"
	"os"
)

// cmdSetup runs kennel's own files plan: "apply" writes them, "plan" prints
// them. doctor --fix and doctor are the commands people type.
func cmdSetup(cfg *Config, args []string) int {
	exe, err := selfPath()
	if err != nil {
		return failf("%v", err)
	}
	outs, handlers, err := planSetup(cfg, exe)
	if err != nil {
		return failf("%v", err)
	}
	switch args[0] {
	case "plan":
		return setupPlan(cfg, outs, handlers)
	case "apply":
		return writeSetup(cfg, outs)
	}
	fmt.Fprintln(os.Stderr, "unknown setup step")
	return 2
}

// cmdLink creates each profile home and its links, as doctor --fix does.
func cmdLink(cfg *Config, only string) int { return linkProfiles(cfg, only) }
