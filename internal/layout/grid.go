package layout

import "math"

// Tiles divides an area into n tiles of equal area with no slot left empty.
//
// It is the geometry of the agent grid, and it is separate from the BSP tree
// on purpose: the grid shows panes that live in different tabs and different
// workspaces, so there is no tree to hang them on, and nothing about it is
// saved or dragged. It is a function of a count and a rectangle.
//
// The tiles are cut in bands. A band is a row in a landscape area, and its
// share of the height is its share of the tiles, which is what keeps the areas
// equal when the count does not factor:
//
//	n=5  ┌──────┬──────┬──────┐ ┐          n=7  ┌────┬────┬────┬────┐ ┐
//	     │  1   │  2   │  3   │ │ 3/5           │ 1  │ 2  │ 3  │ 4  │ │ 4/7
//	     │      │      │      │ │               │    │    │    │    │ │
//	     ├──────┴──┬───┴──────┤ ┤               ├────┴─┬──┴───┬┴────┤ ┤
//	     │    4    │    5     │ │ 2/5           │  5   │  6   │  7  │ │ 3/7
//	     └─────────┴──────────┘ ┘               └──────┴──────┴─────┘ ┘
//
// (each tile in the 5 is 1/3 × 3/5 or 1/2 × 2/5 of the area: a fifth, both
// ways). Rows of equal height would have been simpler, but then the bottom two
// of the five would be half as big again as the top three.
//
// A portrait area gets the transpose: bands are columns, and their share is of
// the width. Portrait is judged in pixels, which for a terminal cell — about
// twice as tall as it is wide — means comparing the width with twice the
// height.
//
// Edges are rounded and sizes taken as the difference between neighbouring
// edges, so the tiles always cover the area exactly: rounding each size on its
// own would open one-cell seams, or overlaps, between them. Every tile is
// within a cell of its exact edges.
func Tiles(n int, area Rect) []Rect {
	if n <= 0 {
		return nil
	}
	portrait := int(area.Width) < 2*int(area.Height)
	// "along" runs across a band, "across" runs from band to band.
	along, across := area.Width, area.Height
	if portrait {
		along, across = across, along
	}

	out := make([]Rect, 0, n)
	placed := 0
	for _, k := range tileBands(n) {
		b0 := cutAt(placed, n, across)
		b1 := cutAt(placed+k, n, across)
		for i := range k {
			t0, t1 := cutAt(i, k, along), cutAt(i+1, k, along)
			if portrait {
				out = append(out, Rect{X: area.X + b0, Y: area.Y + t0, Width: b1 - b0, Height: t1 - t0})
			} else {
				out = append(out, Rect{X: area.X + t0, Y: area.Y + b0, Width: t1 - t0, Height: b1 - b0})
			}
		}
		placed += k
	}
	return out
}

// tileBands is how many tiles each band holds. Up to three tiles are one band;
// up to eight are two, the fuller one first. Past eight (which the agent grid
// never asks for) bands of four keep the function total rather than wrong.
func tileBands(n int) []int {
	var bands int
	switch {
	case n <= 3:
		bands = 1
	case n <= 8:
		bands = 2
	default:
		bands = (n + 3) / 4
	}
	out := make([]int, bands)
	for i := range out {
		out[i] = n / bands
		if i < n%bands {
			out[i]++
		}
	}
	return out
}

// cutAt is the cell a length is cut at, i parts of n along.
func cutAt(i, n int, length uint16) uint16 {
	return uint16(math.Round(float64(length) * float64(i) / float64(n)))
}
