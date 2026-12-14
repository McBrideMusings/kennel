package main

import (
	"fmt"
	"os"
)

// cmdStatus is one short screen: what this directory gets, how the vault
// stands against its home, and how many problems doctor finds. doctor stays
// the full check.
func cmdStatus(cfg *Config, args []string) int {
	if len(args) != 0 {
		return failf("usage: kennel status")
	}
	dir, err := os.Getwd()
	if err != nil {
		return failf("%v", err)
	}
	if code := cmdWhich(cfg, dir); code != 0 {
		return code
	}
	fmt.Println(vaultLine(cfg))
	r := doctorChecks(cfg, false)
	switch r.Problems {
	case 0:
		fmt.Println("doctor\t0 problems")
	default:
		fmt.Printf("doctor\t%d problem(s); run `kennel doctor`\n", r.Problems)
	}
	return 0
}

// vaultLine says how the vault stands against its home as of the last sync,
// without the network.
func vaultLine(cfg *Config) string {
	v := vaultAt()
	if _, err := os.Stat(v.gitDir + "/HEAD"); err != nil {
		return "vault\tnone yet at " + tilde(v.dir)
	}
	remote, err := vaultRemote()
	if err != nil {
		return fmt.Sprintf("vault\t%v", err)
	}
	v.remote = remote
	st := v.state(cfg)
	switch {
	case remote == "":
		return "vault\tno [vault] home: it never syncs"
	case !st.Synced:
		return fmt.Sprintf("vault\thome %s: never synced, %d local commits", remote, st.Ahead)
	}
	line := fmt.Sprintf("vault\thome %s: %d ahead, %d behind as of the last sync", remote, st.Ahead, st.Behind)
	if n := len(st.Conflicts) + len(st.Dangling); n > 0 {
		line += fmt.Sprintf("; %d conflict copy or dangling link(s)", n)
	}
	return line
}
