package layout

import (
	"slices"
	"testing"
)

// The two properties the agent grid is for: the tiles cover the whole area
// with no seam and no overlap, and they are all the same size to within the
// rounding a cell grid forces.
func TestTilesCoverTheAreaEvenly(t *testing.T) {
	areas := map[string]Rect{
		"landscape": {Width: 243, Height: 71},
		"portrait":  {Width: 90, Height: 120},
		"offset":    {X: 7, Y: 3, Width: 200, Height: 60},
	}
	for name, area := range areas {
		for n := 1; n <= 8; n++ {
			tiles := Tiles(n, area)
			if len(tiles) != n {
				t.Fatalf("%s n=%d: got %d tiles", name, n, len(tiles))
			}
			owner := map[[2]uint16]int{}
			for i, r := range tiles {
				for x := r.X; x < r.X+r.Width; x++ {
					for y := r.Y; y < r.Y+r.Height; y++ {
						if j, dup := owner[[2]uint16{x, y}]; dup {
							t.Fatalf("%s n=%d: tiles %d and %d both cover %d,%d", name, n, j, i, x, y)
						}
						owner[[2]uint16{x, y}] = i
					}
				}
			}
			if want := int(area.Width) * int(area.Height); len(owner) != want {
				t.Fatalf("%s n=%d: %d cells covered, want %d", name, n, len(owner), want)
			}
			// Each edge is off by at most half a cell, so a tile's area is
			// within one row plus one column of the exact share.
			share := float64(area.Width) * float64(area.Height) / float64(n)
			for i, r := range tiles {
				got := float64(r.Width) * float64(r.Height)
				if slack := float64(r.Width) + float64(r.Height); got < share-slack || got > share+slack {
					t.Errorf("%s n=%d tile %d: area %.0f, want %.0f ± %.0f", name, n, i, got, share, slack)
				}
			}
		}
	}
}

func TestTileBands(t *testing.T) {
	want := map[int][]int{
		1: {1}, 2: {2}, 3: {3}, 4: {2, 2}, 5: {3, 2}, 6: {3, 3}, 7: {4, 3}, 8: {4, 4},
		9: {3, 3, 3},
	}
	for n, w := range want {
		if got := tileBands(n); !slices.Equal(got, w) {
			t.Errorf("tileBands(%d) = %v, want %v", n, got, w)
		}
	}
}

// A tall window stacks what a wide one lays side by side.
func TestTilesTransposeForPortrait(t *testing.T) {
	wide := Tiles(2, Rect{Width: 200, Height: 60})
	if wide[0].Height != 60 || wide[1].X != 100 {
		t.Errorf("landscape pair = %+v, want side by side", wide)
	}
	tall := Tiles(2, Rect{Width: 80, Height: 100})
	if tall[0].Width != 80 || tall[1].Y != 50 {
		t.Errorf("portrait pair = %+v, want stacked", tall)
	}
}

func TestTilesNone(t *testing.T) {
	if got := Tiles(0, Rect{Width: 10, Height: 10}); got != nil {
		t.Errorf("Tiles(0) = %v, want nil", got)
	}
}
