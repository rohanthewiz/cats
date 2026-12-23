package app

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// The agent grid: which agents are on it, and in which tile.
//
// This file is the part of the grid that is a policy rather than a screen: it
// knows agents and slots, and nothing about windows, rects or terminals. The
// window half is cmd/catway/agentgrid.go, and the geometry is layout.Tiles.
//
//	agents rollup ──► AgentSlots.Sync ──► []pane, in tile order
//	                                         │
//	                       layout.Tiles ◄────┘──► rects, PTY sizes, frames

// AgentGridMax is how many agents a grid holds. Eight is where a tile on a
// laptop screen stops being wide enough to read a conversation in.
const AgentGridMax = 8

// AgentGridHold is how long a tile outlives its agent. Quitting an agent and
// starting it again is one act to the person doing it, and closing the tile in
// between would resize every other terminal on the screen twice.
const AgentGridHold = 3 * time.Second

// GridAgent is one running agent as the slot policy sees it.
type GridAgent struct {
	Pane  uint32
	State string // the rollup's state: "blocked", "working", "idle", …
	Seen  bool   // false: it finished and nobody has looked yet
	Since time.Duration
}

// gridRank orders agents by how much they need the user, most first. Only used
// to decide WHO gets a tile when there are more agents than tiles, never where
// the tile goes: a grid that re-sorted itself on every state change would move
// the terminal somebody is reading.
func gridRank(a GridAgent) int {
	switch {
	case a.State == "blocked":
		return 0
	case a.State == "idle" && !a.Seen:
		return 1
	case a.State == "working":
		return 2
	}
	return 3
}

// AgentSlots is a grid's tiles in order. The zero value is an empty grid.
//
// Tiles are stable. An agent keeps its slot for as long as it runs, a new agent
// takes a free slot at the end, and a slot that empties while others are
// waiting is handed to one of them where it is. The one exception is a pane the
// user asks for by name (Sync's keep), which takes the least needed tile when
// none is free.
type AgentSlots struct {
	// Max caps the tiles below AgentGridMax; zero is AgentGridMax. It may change
	// between Syncs (a foldable phone opened or shut).
	Max   int
	slots []agentSlot
	// More and MoreBlocked describe the agents left without a tile by the last
	// Sync.
	More        int
	MoreBlocked bool
}

type agentSlot struct {
	pane uint32
	// goneAt is when the pane stopped running an agent, zero while it runs one.
	goneAt time.Time
}

// Panes is the tiles' panes in slot order.
func (s *AgentSlots) Panes() []uint32 {
	out := make([]uint32, len(s.slots))
	for i, sl := range s.slots {
		out[i] = sl.pane
	}
	return out
}

// Index is the slot a pane has, -1 for none.
func (s *AgentSlots) Index(pane uint32) int {
	return slices.IndexFunc(s.slots, func(sl agentSlot) bool { return sl.pane == pane })
}

// limit is how many tiles there may be.
func (s *AgentSlots) limit() int {
	if s.Max <= 0 || s.Max > AgentGridMax {
		return AgentGridMax
	}
	return s.Max
}

// shrink drops tiles down to the limit, after Max was lowered. The ones to go
// are those that need the user least, latest tile first among equals, and never
// keep. A tile whose agent quit is the least of all. The rest stay in order.
func (s *AgentSlots) shrink(agents []GridAgent, keep uint32) {
	over := len(s.slots) - s.limit()
	if over <= 0 {
		return
	}
	rank := make(map[uint32]int, len(agents))
	for _, a := range agents {
		rank[a.Pane] = 1 + gridRank(a) // 0 is left to mean "not running"
	}
	need := func(sl agentSlot) int {
		switch r := rank[sl.pane]; {
		case sl.pane == keep:
			return -1
		case r == 0:
			return math.MaxInt
		default:
			return r
		}
	}
	order := slices.Clone(s.slots)
	slices.SortStableFunc(order, func(a, b agentSlot) int { return cmp.Compare(need(a), need(b)) })
	drop := order[len(order)-over:]
	s.slots = slices.DeleteFunc(s.slots, func(sl agentSlot) bool { return slices.Contains(drop, sl) })
}

// admit gives a pane that was asked for by name a tile, if it has none. It may
// put the grid one over its limit, which shrink then settles by the rule it
// always uses, so the caller runs that next.
//
// The pane need not run an agent: a plugin's pane can be read from a phone like
// any other. The hold is spent from the start, because the hold is for an agent
// that has just quit, and this one may never have had one. Such a tile is there
// for as long as it is asked for and not three seconds longer.
func (s *AgentSlots) admit(pane uint32, now time.Time) {
	if s.Index(pane) < 0 {
		s.slots = append(s.slots, agentSlot{pane: pane, goneAt: now.Add(-AgentGridHold)})
	}
}

// Sync reconciles the slots with the agents running now.
//
// agents is every running agent, in session order (workspace, tab, layout).
// exists reports whether a pane is still there at all: a tile whose agent quit
// is held for AgentGridHold, but a tile whose pane closed has nothing to show
// and goes at once. keep is the pane being typed into, 0 for none; its tile is
// held for as long as that is true. An agent that quits leaves a shell prompt
// behind, and taking the tile away from under somebody typing at it would hand
// their keystrokes to whichever agent got the focus next. A keep with no tile is
// given one. In a window the focus is always on a tile, so that is only ever a
// viewer naming the pane it has opened.
//
// It reports whether the tiles changed, and when to call again for a tile that
// is being held (0 = nothing is waiting on time).
func (s *AgentSlots) Sync(agents []GridAgent, exists func(uint32) bool, keep uint32, now time.Time) (changed bool, recheck time.Duration) {
	before := s.Panes()
	if keep != 0 && exists(keep) {
		s.admit(keep, now)
	}
	s.shrink(agents, keep) // before the count, so that a dropped agent is in it
	running := make(map[uint32]bool, len(agents))
	for _, a := range agents {
		running[a.Pane] = true
	}

	// Who is waiting for a tile, neediest first. Among equals the one whose
	// state moved most recently, then session order (the sort is stable).
	var waiting []GridAgent
	for _, a := range agents {
		if s.Index(a.Pane) < 0 {
			waiting = append(waiting, a)
		}
	}
	slices.SortStableFunc(waiting, func(a, b GridAgent) int {
		return cmp.Or(cmp.Compare(gridRank(a), gridRank(b)), cmp.Compare(a.Since, b.Since))
	})

	kept := make([]agentSlot, 0, s.limit())
	for _, sl := range s.slots {
		if running[sl.pane] {
			sl.goneAt = time.Time{}
			kept = append(kept, sl)
			continue
		}
		if exists(sl.pane) {
			if sl.goneAt.IsZero() {
				sl.goneAt = now
			}
			left := AgentGridHold - now.Sub(sl.goneAt)
			if left > 0 || sl.pane == keep {
				kept = append(kept, sl)
				// A kept tile is not waiting on time: it goes when the focus
				// does, and moving the focus syncs the grid.
				if left > 0 && (recheck == 0 || left < recheck) {
					recheck = left
				}
				continue
			}
		}
		// The slot is free. Handing it to a waiting agent where it is keeps
		// every other tile in place.
		if len(waiting) > 0 {
			kept = append(kept, agentSlot{pane: waiting[0].Pane})
			waiting = waiting[1:]
		}
	}
	n := min(len(waiting), s.limit()-len(kept))
	for _, a := range waiting[:n] {
		kept = append(kept, agentSlot{pane: a.Pane})
	}
	waiting = waiting[n:]

	// A grid that is just opening has no places to keep yet, so it opens in
	// session order: the same order the sidebar lists the agents in. A pane that
	// was asked for and runs no agent has no place in that order, and goes last.
	if len(before) == 0 {
		order := make(map[uint32]int, len(agents))
		for i, a := range agents {
			order[a.Pane] = i
		}
		at := func(sl agentSlot) int {
			if i, ok := order[sl.pane]; ok {
				return i
			}
			return len(agents)
		}
		slices.SortStableFunc(kept, func(a, b agentSlot) int { return at(a) - at(b) })
	}

	s.slots = kept
	s.More = len(waiting)
	s.MoreBlocked = slices.ContainsFunc(waiting, func(a GridAgent) bool { return a.State == "blocked" })
	return !slices.Equal(before, s.Panes()), recheck
}

// agentGridBackend is the optional half of the Backend seam for the agent grid,
// on the navHistoryBackend pattern: the grid belongs to a window, so only a
// backend that has windows implements it.
type agentGridBackend interface {
	// SetAgentGrid turns the issuing window's grid on or off (agents.grid).
	SetAgentGrid(r Responder, p AgentGridParams)
	// AgentGridCommand offers a command to the issuing window's grid before the
	// command table sees it, and reports whether the grid answered it. The
	// focus and layout commands are defined over a workspace's active tab,
	// which is not what a window with its grid on is showing: "focus the pane
	// to the left" means the tile to the left there.
	AgentGridCommand(name string, dec ParamDecoder, r Responder) bool
}

// setAgentGrid runs agents.grid. A backend with no windows has nowhere to show
// one, and says so rather than acknowledging a call that did nothing.
func (d *Dispatcher) setAgentGrid(p AgentGridParams, r Responder) {
	if gb, ok := d.backend.(agentGridBackend); ok {
		gb.SetAgentGrid(r, p)
		return
	}
	r.Fail("the agent grid needs a window to show it in")
}
