package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
)

// `kennel context rex-place [BLOCK]` prints where a Rex pane sits in its
// window and the command that recreates it there, so an agent records it
// before it closes the pane. It goes with the built-in rex context, whose
// text tells the agent to run it.

// rexLayout is one node of a window's tiled layout in `rex window inspect --json`.
type rexLayout struct {
	BlockID string `json:"block_id"`
	Split   *struct {
		Direction string     `json:"direction"` // horizontal: before is left; vertical: before is above
		Ratio     float64    `json:"ratio"`     // before's share
		Before    *rexLayout `json:"before"`
		After     *rexLayout `json:"after"`
	} `json:"split"`
}

type rexWindow struct {
	SessionID string `json:"session_id"`
	WindowID  string `json:"window_id"`
	Label     string `json:"label"`
	Layers    []struct {
		Kind   string     `json:"kind"`
		Layout *rexLayout `json:"layout"`
		Blocks []struct {
			BlockID string `json:"block_id"`
			Label   string `json:"label"`
		} `json:"blocks"`
	} `json:"layers"`
}

// rexPlace is a block's placement: Side is where it sits relative to
// Neighbour (right, left, above, below), Ratio its percent of that split.
// Exact is false when the other side of its split holds several blocks:
// Neighbour is then the one touching it, and splitting that one alone
// gives a smaller pane than before.
type rexPlace struct {
	Session        string   `json:"session"`
	Window         string   `json:"window"`
	WindowLabel    string   `json:"window_label"`
	Block          string   `json:"block"`
	Label          string   `json:"label"`
	Side           string   `json:"side"`
	Neighbour      string   `json:"neighbour"`
	NeighbourLabel string   `json:"neighbour_label"`
	Ratio          int      `json:"ratio"`
	Exact          bool     `json:"exact"`
	OtherSide      []string `json:"other_side"` // every block across the split
	Restore        string   `json:"restore"`
}

// leaves lists a layout's blocks, before before after.
func (l *rexLayout) leaves() []string {
	if l == nil {
		return nil
	}
	if l.Split == nil {
		return []string{l.BlockID}
	}
	return append(l.Split.Before.leaves(), l.Split.After.leaves()...)
}

// edge is the block of l touching its after edge (after is true) or its
// before edge, along direction.
func (l *rexLayout) edge(direction string, after bool) string {
	for l.Split != nil {
		if l.Split.Direction != direction {
			l = l.Split.Before // either child touches this edge; take the first
		} else if after {
			l = l.Split.After
		} else {
			l = l.Split.Before
		}
	}
	return l.BlockID
}

// placeIn finds block in a window's layout and computes its placement.
func placeIn(w rexWindow, block string) (rexPlace, error) {
	p := rexPlace{Session: w.SessionID, Window: w.WindowID, WindowLabel: w.Label}
	labels := map[string]string{}
	var found *rexLayout
	var parentOf func(l *rexLayout) *rexLayout
	parentOf = func(l *rexLayout) *rexLayout {
		if l == nil || l.Split == nil {
			return nil
		}
		for _, c := range []*rexLayout{l.Split.Before, l.Split.After} {
			if c != nil && c.Split == nil && matchesBlock(c.BlockID, block) {
				return l
			}
			if q := parentOf(c); q != nil {
				return q
			}
		}
		return nil
	}
	for _, layer := range w.Layers {
		for _, b := range layer.Blocks {
			labels[b.BlockID] = b.Label
		}
		for _, id := range layer.Layout.leaves() {
			if matchesBlock(id, block) {
				p.Block = id
				if layer.Kind != "tiled" {
					return p, fmt.Errorf("block %s is in a %s layer, not the tiled layout", short(id), layer.Kind)
				}
				found = parentOf(layer.Layout)
				if found == nil {
					return p, fmt.Errorf("block %s is the only block in window %s; closing it closes the window", short(id), w.Label)
				}
			}
		}
	}
	if p.Block == "" {
		return p, fmt.Errorf("no block %s in window %s", block, w.WindowID)
	}
	p.Label = labels[p.Block]
	s := found.Split
	before := s.Before.Split == nil && s.Before.BlockID == p.Block
	other := s.After
	share := s.Ratio
	if !before {
		other, share = s.Before, 1-s.Ratio
	}
	switch {
	case s.Direction == "horizontal" && before:
		p.Side = "left"
	case s.Direction == "horizontal":
		p.Side = "right"
	case before:
		p.Side = "above"
	default:
		p.Side = "below"
	}
	// The neighbour is the block across the split that touches this one.
	p.Neighbour = other.edge(s.Direction, !before)
	p.NeighbourLabel = labels[p.Neighbour]
	p.OtherSide = other.leaves()
	p.Exact = other.Split == nil
	p.Ratio = int(math.Round(share * 100))
	p.Restore = fmt.Sprintf("rex run -s %s -w %s -b %s --split %s --ratio %d --label %s -- <command>",
		p.Session, p.Window, p.Neighbour, p.Side, p.Ratio, shellQuote(p.Label))
	return p, nil
}

func matchesBlock(id, want string) bool {
	return id == want || strings.HasSuffix(id, want)
}

func short(id string) string {
	if len(id) > 6 {
		return id[len(id)-6:]
	}
	return id
}

func rexJSON(v any, args ...string) error {
	out, err := exec.Command("rex", args...).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("rex %s: %s", strings.Join(args, " "), strings.TrimSpace(string(ee.Stderr)))
		}
		return fmt.Errorf("rex %s: %v", strings.Join(args, " "), err)
	}
	return json.Unmarshal(out, v)
}

func cmdRexPlace(args []string) int {
	asJSON := false
	var block string
	for _, a := range args {
		switch {
		case a == "--json":
			asJSON = true
		case block == "" && !strings.HasPrefix(a, "-"):
			block = a
		default:
			return failf("usage: kennel context rex-place [BLOCK] [--json]")
		}
	}
	if block == "" {
		block = os.Getenv("REX_BLOCK")
	}
	if block == "" {
		return failf("name a block: kennel context rex-place BLOCK (REX_BLOCK is unset)")
	}
	var bi struct {
		SessionID string `json:"session_id"`
		Block     struct {
			BlockID  string `json:"block_id"`
			WindowID string `json:"window_id"`
		} `json:"block"`
	}
	if err := rexJSON(&bi, "block", "inspect", block, "--json"); err != nil {
		return failf("%v", err)
	}
	var w rexWindow
	if err := rexJSON(&w, "window", "inspect", bi.Block.WindowID, "-s", bi.SessionID, "--json"); err != nil {
		return failf("%v", err)
	}
	p, err := placeIn(w, bi.Block.BlockID)
	if err != nil {
		return failf("%v", err)
	}
	if asJSON {
		b, _ := json.MarshalIndent(p, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	fmt.Printf("block      %s %q\n", short(p.Block), p.Label)
	fmt.Printf("session    %s\n", p.Session)
	fmt.Printf("window     %s %q\n", p.Window, p.WindowLabel)
	fmt.Printf("place      %s %s %q, %d%% of the split\n", p.Side, short(p.Neighbour), p.NeighbourLabel, p.Ratio)
	if !p.Exact {
		var others []string
		for _, id := range p.OtherSide {
			others = append(others, short(id))
		}
		fmt.Printf("note       the other side holds %s; splitting %s alone gives a smaller pane, so after recreating it, resize to match (rex resize)\n", strings.Join(others, ", "), short(p.Neighbour))
	}
	fmt.Printf("restore    %s\n", p.Restore)
	return 0
}
