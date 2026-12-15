package layout

import (
	"math/rand"
	"testing"

	"trex/internal/rexapi"
)

// split builds a random layout tree with normalized rects.
func split(r *rand.Rand, rect [4]float64, depth int, n *int) *rexapi.Node {
	if depth == 0 || r.Intn(3) == 0 {
		*n++
		return &rexapi.Node{Rect: rect, BlockID: string(rune('a' + *n))}
	}
	ratio := 0.2 + r.Float64()*0.6
	if r.Intn(2) == 0 {
		w1 := rect[2] * ratio
		return &rexapi.Node{Rect: rect, Split: &rexapi.Split{Direction: "horizontal", Ratio: ratio,
			Before: split(r, [4]float64{rect[0], rect[1], w1, rect[3]}, depth-1, n),
			After:  split(r, [4]float64{rect[0] + w1, rect[1], rect[2] - w1, rect[3]}, depth-1, n)}}
	}
	h1 := rect[3] * ratio
	return &rexapi.Node{Rect: rect, Split: &rexapi.Split{Direction: "vertical", Ratio: ratio,
		Before: split(r, [4]float64{rect[0], rect[1], rect[2], h1}, depth-1, n),
		After:  split(r, [4]float64{rect[0], rect[1] + h1, rect[2], rect[3] - h1}, depth-1, n)}}
}

// Every cell of the area is exactly one pane cell or one separator cell.
func TestNoGapsNoOverlaps(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for iter := 0; iter < 2000; iter++ {
		n := 0
		root := split(r, [4]float64{0, 0, 1, 1}, 3, &n)
		w := &rexapi.Window{Layers: []rexapi.Layer{{Kind: "tiled", Layout: root}}}
		area := Rect{0, 1, 40 + r.Intn(160), 10 + r.Intn(50)}
		lw := Build(w, area)
		degenerate := false
		for _, p := range lw.Panes {
			if p.Rect.W <= 1 || p.Rect.H <= 1 {
				degenerate = true // too small to tile; the server won't send these
			}
		}
		if degenerate {
			continue
		}
		owner := make([]int, area.W*area.H)
		for i, p := range lw.Panes {
			for y := p.Rect.Y; y < p.Rect.Y+p.Rect.H; y++ {
				for x := p.Rect.X; x < p.Rect.X+p.Rect.W; x++ {
					if !area.Contains(x, y) {
						t.Fatalf("iter %d: pane %d outside area", iter, i)
					}
					k := (y-area.Y)*area.W + (x - area.X)
					if owner[k] != 0 {
						t.Fatalf("iter %d: overlap at %d,%d", iter, x, y)
					}
					owner[k] = i + 1
				}
			}
		}
		for k := range owner {
			if owner[k] != 0 && lw.Sep[k] {
				t.Fatalf("iter %d: pane cell %d is also a separator", iter, k)
			}
			if owner[k] == 0 && !lw.Sep[k] {
				t.Fatalf("iter %d: gap at cell %d,%d (area %v)", iter, k%area.W, k/area.W, area)
			}
		}
	}
}

func TestTwoPanes(t *testing.T) {
	root := &rexapi.Node{Rect: [4]float64{0, 0, 1, 1}, Split: &rexapi.Split{Direction: "horizontal", Ratio: 0.5,
		Before: &rexapi.Node{Rect: [4]float64{0, 0, 0.5, 1}, BlockID: "a"},
		After:  &rexapi.Node{Rect: [4]float64{0.5, 0, 0.5, 1}, BlockID: "b"}}}
	w := &rexapi.Window{Layers: []rexapi.Layer{{Kind: "tiled", Layout: root}}}
	lw := Build(w, Rect{0, 0, 81, 24})
	a, b := lw.Find("a"), lw.Find("b")
	if a.Rect != (Rect{0, 0, 40, 24}) || b.Rect != (Rect{41, 0, 40, 24}) {
		t.Fatalf("a %v b %v", a.Rect, b.Rect)
	}
	if len(lw.Borders) != 1 || !lw.Borders[0].Vertical || lw.Borders[0].Pos != 40 {
		t.Fatalf("borders %+v", lw.Borders)
	}
}
