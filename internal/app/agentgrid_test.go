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
