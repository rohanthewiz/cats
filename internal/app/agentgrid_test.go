package app

import (
	"slices"
	"testing"
	"time"
)

func gridAgents(panes ...uint32) []GridAgent {
	out := make([]GridAgent, len(panes))
	for i, p := range panes {
		out[i] = GridAgent{Pane: p, State: "working", Seen: true}
	}
	return out
}

func anyPane(uint32) bool { return true }

func wantPanes(t *testing.T, s *AgentSlots, want ...uint32) {
	t.Helper()
	if got := s.Panes(); !slices.Equal(got, want) {
		t.Fatalf("tiles = %v, want %v", got, want)
	}
}

// With more agents than tiles the ones that need the user get in, and the tiles
// still open in session order.
func TestAgentSlotsPickTheNeediestAndOpenInSessionOrder(t *testing.T) {
	agents := gridAgents(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	agents[0].State = "idle"    // seen and idle: least in need
	agents[1].State = "idle"    // likewise
	agents[8].State = "blocked" // pane 9
	agents[9].State = "idle"    // pane 10 finished, nobody has looked
	agents[9].Seen = false

	var s AgentSlots
	if changed, _ := s.Sync(agents, anyPane, 0, time.Now()); !changed {
		t.Fatal("filling an empty grid reported no change")
	}
	wantPanes(t, &s, 3, 4, 5, 6, 7, 8, 9, 10)
	if s.More != 2 || s.MoreBlocked {
		t.Fatalf("more = %d blocked=%v, want 2 and not blocked", s.More, s.MoreBlocked)
	}

	// A left-out agent blocking is what the chip warns about. It does not take
	// anybody's tile.
	agents[0].State = "blocked"
	if changed, _ := s.Sync(agents, anyPane, 0, time.Now()); changed {
		t.Fatal("a state change moved the tiles")
	}
	if !s.MoreBlocked {
		t.Fatal("a blocked agent without a tile is not reported")
	}
}

// Tiles do not move under the reader: new agents go to the end, and a freed
// slot is refilled where it is.
func TestAgentSlotsAreStable(t *testing.T) {
	var s AgentSlots
	s.Sync(gridAgents(5, 6), anyPane, 0, time.Now())
	s.Sync(gridAgents(1, 5, 6), anyPane, 0, time.Now()) // 1 sorts first in the session
	wantPanes(t, &s, 5, 6, 1)

	var full AgentSlots
	full.Sync(gridAgents(1, 2, 3, 4, 5, 6, 7, 8, 9), anyPane, 0, time.Now())
	wantPanes(t, &full, 1, 2, 3, 4, 5, 6, 7, 8)
	closed := func(p uint32) bool { return p != 3 }
	full.Sync(gridAgents(1, 2, 4, 5, 6, 7, 8, 9), closed, 0, time.Now())
	wantPanes(t, &full, 1, 2, 9, 4, 5, 6, 7, 8)
	if full.More != 0 {
		t.Fatalf("more = %d, want 0", full.More)
	}
}

// Quitting an agent and starting it again must not resize the others.
func TestAgentSlotsHoldATileWhoseAgentQuit(t *testing.T) {
	now := time.Now()
	var s AgentSlots
	s.Sync(gridAgents(1, 2), anyPane, 0, now)

	changed, recheck := s.Sync(gridAgents(1), anyPane, 0, now)
	if changed || recheck != AgentGridHold {
		t.Fatalf("changed=%v recheck=%v, want the tile held for %v", changed, recheck, AgentGridHold)
	}
	// Back within the hold: as if it never left, including the clock.
	s.Sync(gridAgents(1, 2), anyPane, 0, now.Add(time.Second))
	if changed, recheck = s.Sync(gridAgents(1), anyPane, 0, now.Add(4*time.Second)); changed || recheck != AgentGridHold {
		t.Fatalf("changed=%v recheck=%v, want a fresh hold", changed, recheck)
	}
	if changed, _ = s.Sync(gridAgents(1), anyPane, 0, now.Add(4*time.Second+AgentGridHold)); !changed {
		t.Fatal("the tile outlived its hold")
	}
	wantPanes(t, &s, 1)
}

// The tile being typed into stays: its agent quitting leaves a shell prompt, and
// the user is at it.
func TestAgentSlotsKeepTheFocusedTile(t *testing.T) {
	now := time.Now()
	var s AgentSlots
	s.Sync(gridAgents(1, 2), anyPane, 2, now)
	s.Sync(gridAgents(1), anyPane, 2, now)
	changed, recheck := s.Sync(gridAgents(1), anyPane, 2, now.Add(time.Hour))
	if changed || recheck != 0 {
		t.Fatalf("changed=%v recheck=%v, want the focused tile kept with no timer", changed, recheck)
	}
	// The focus moves on, and the tile goes with it.
	if changed, _ = s.Sync(gridAgents(1), anyPane, 1, now.Add(time.Hour)); !changed {
		t.Fatal("the abandoned tile stayed")
	}
	// A closed pane has nothing to keep, focused or not.
	if changed, _ = s.Sync(nil, func(uint32) bool { return false }, 1, now.Add(time.Hour)); !changed {
		t.Fatal("a closed pane kept its tile")
	}
	wantPanes(t, &s)
}

// A phone has room for two. Folding a foldable shut lowers the cap with tiles
// up: the ones that need the user stay, in the places they had.
func TestAgentSlotsCap(t *testing.T) {
	now := time.Now()
	agents := gridAgents(1, 2, 3, 4, 5)
	agents[4].State = "blocked"
	s := AgentSlots{Max: 4}
	s.Sync(agents, anyPane, 0, now)
	wantPanes(t, &s, 1, 2, 3, 5)
	if s.More != 1 {
		t.Fatalf("more = %d, want 1", s.More)
	}

	agents[1].State, agents[1].Seen = "idle", false // 2 finished
	s.Max = 2
	if changed, _ := s.Sync(agents, anyPane, 0, now); !changed {
		t.Fatal("lowering the cap reported no change")
	}
	wantPanes(t, &s, 2, 5)
	if s.More != 3 || s.MoreBlocked {
		t.Fatalf("more = %d blocked=%v, want the dropped tiles counted", s.More, s.MoreBlocked)
	}

	// Opened again: the two stay put and the room is filled after them.
	s.Max = 4
	s.Sync(agents, anyPane, 0, now)
	wantPanes(t, &s, 2, 5, 1, 3)

	// The tile being read is kept whatever its need, and one whose agent quit is
	// the first to go.
	s.Max = 2
	s.Sync(gridAgents(1, 3, 5), anyPane, 3, now)
	wantPanes(t, &s, 5, 3)

	// Out of range is the server's own limit.
	for _, m := range []int{-1, 0, 99} {
		if got := (&AgentSlots{Max: m}).limit(); got != AgentGridMax {
			t.Errorf("Max %d gives %d tiles, want %d", m, got, AgentGridMax)
		}
	}
}

// A pane asked for by name has a tile, agent or not, for exactly as long as it
// is asked for.
func TestAgentSlotsGiveANamedPaneATile(t *testing.T) {
	now := time.Now()
	agents := gridAgents(1, 2, 3)
	agents[2].State = "blocked"

	// Alone: it is chosen over the agent that needs the user most.
	s := AgentSlots{Max: 1}
	s.Sync(agents, anyPane, 2, now)
	wantPanes(t, &s, 2)
	if s.More != 2 || !s.MoreBlocked {
		t.Fatalf("more = %d blocked=%v, want the other two counted", s.More, s.MoreBlocked)
	}
	s.Sync(agents, anyPane, 1, now)
	wantPanes(t, &s, 1)

	// Pane 9 runs no agent. It is not waiting on a restart, so nothing is timed.
	changed, recheck := s.Sync(agents, anyPane, 9, now)
	if !changed || recheck != 0 {
		t.Fatalf("changed=%v recheck=%v, want a tile with no timer", changed, recheck)
	}
	wantPanes(t, &s, 9)
	s.Sync(agents, anyPane, 0, now)
	wantPanes(t, &s, 3) // let go: at once, and to the neediest

	// On a full grid it takes the least needed place, and leaves the others.
	s = AgentSlots{Max: 2}
	s.Sync(agents, anyPane, 0, now)
	wantPanes(t, &s, 1, 3)
	s.Sync(agents, anyPane, 2, now)
	wantPanes(t, &s, 3, 2)

	// A grid that opens with one is in session order all the same, with a pane
	// that has no place in that order last.
	s = AgentSlots{}
	s.Sync(agents, anyPane, 2, now)
	wantPanes(t, &s, 1, 2, 3)
	s = AgentSlots{}
	s.Sync(agents, anyPane, 9, now)
	wantPanes(t, &s, 1, 2, 3, 9)

	// A pane that is not there gets nothing.
	s = AgentSlots{Max: 1}
	s.Sync(nil, func(uint32) bool { return false }, 9, now)
	wantPanes(t, &s)
}
