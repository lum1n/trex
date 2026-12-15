// Package layout turns a Rex window's normalized layout into cell
// rectangles, with one-cell borders between panes as tmux draws them.
package layout

import (
	"math"

	"trex/internal/rexapi"
)

// Rect is a rectangle of cells.
type Rect struct{ X, Y, W, H int }

// Contains reports whether (x, y) is inside r.
func (r Rect) Contains(x, y int) bool {
	return x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H
}

// Pane is a block placed on screen.
type Pane struct {
	BlockID  string
	Rect     Rect // where the pane's cells go
	Floating bool
	Frame    Rect // for floating panes, the box drawn around Rect
	Layer    int  // index of the layer in the window
}

// Border is a separator between two tiled panes, for mouse resizing.
type Border struct {
	Vertical bool // a vertical line: the split is horizontal (left|right)
	Pos      int  // column (vertical) or row (horizontal) of the line
	From, To int  // extent along the line, To exclusive
	Before   string
	After    string
	Start    int // where the split's space starts (column or row)
	Size     int // the split's whole space, in cells
}

// Window is a window laid out in an area.
type Window struct {
	Area    Rect
	Panes   []Pane // back to front
	Borders []Border
	Zoomed  string
	// Sep marks separator cells; index y*Area.W+x relative to Area.
	Sep []bool
}

// edge maps a fraction to a cell edge.
func edge(f float64, n int) int {
	v := int(math.Round(f * float64(n)))
	if v < 0 {
		return 0
	}
	if v > n {
		return n
	}
	return v
}

// cellRect maps a normalized rect to cells inside area, leaving the last
// column and row for a separator unless the rect touches area's edge.
func cellRect(r [4]float64, area Rect) (Rect, bool, bool) {
	x0 := edge(r[0], area.W)
	y0 := edge(r[1], area.H)
	x1 := edge(r[0]+r[2], area.W)
	y1 := edge(r[1]+r[3], area.H)
	right := x1 < area.W
	bottom := y1 < area.H
	if right {
		x1--
	}
	if bottom {
		y1--
	}
	if x1 <= x0 {
		x1 = x0 + 1
	}
	if y1 <= y0 {
		y1 = y0 + 1
	}
	return Rect{area.X + x0, area.Y + y0, x1 - x0, y1 - y0}, right, bottom
}

// Build lays out window w in area.
func Build(w *rexapi.Window, area Rect) *Window {
	out := &Window{Area: area, Sep: make([]bool, area.W*area.H)}
	if w == nil || area.W <= 0 || area.H <= 0 {
		return out
	}
	out.Zoomed = w.TiledZoomedBlockID
	for li, l := range w.Layers {
		if l.State == "minimized" {
			continue
		}
		if l.Kind == "tiled" || (li == 0 && l.Kind != "floating") {
			if out.Zoomed != "" {
				out.Panes = append(out.Panes, Pane{BlockID: out.Zoomed, Rect: area, Layer: li})
				continue
			}
			out.tile(l.Layout, area, 0, 0, area.W, area.H, li)
			continue
		}
		// Floating: a box at bounds, the pane inside it.
		b := l.Bounds
		x0, y0 := edge(b[0], area.W), edge(b[1], area.H)
		x1, y1 := edge(b[0]+b[2], area.W), edge(b[1]+b[3], area.H)
		frame := Rect{area.X + x0, area.Y + y0, x1 - x0, y1 - y0}
		if frame.W < 3 || frame.H < 3 {
			continue
		}
		inner := Rect{frame.X + 1, frame.Y + 1, frame.W - 2, frame.H - 2}
		if w.ZoomedBlockID != "" && w.ZoomedBlockID != w.TiledZoomedBlockID && w.Block(w.ZoomedBlockID) != nil && layerHas(l, w.ZoomedBlockID) {
			out.Panes = append(out.Panes, Pane{BlockID: w.ZoomedBlockID, Rect: area, Layer: li})
			continue
		}
		// A floating layer's own layout is laid out inside the box.
		l.Layout.Leaves(func(n *rexapi.Node) {
			// Node rects are fractions of the window; map them into the
			// box relative to the layer's bounds.
			fx := (n.Rect[0] - b[0]) / nz(b[2])
			fy := (n.Rect[1] - b[1]) / nz(b[3])
			fw := n.Rect[2] / nz(b[2])
			fh := n.Rect[3] / nz(b[3])
			r, _, _ := cellRect([4]float64{fx, fy, fw, fh}, inner)
			out.Panes = append(out.Panes, Pane{BlockID: n.BlockID, Rect: r, Floating: true, Frame: frame, Layer: li})
		})
	}
	return out
}

func layerHas(l rexapi.Layer, id string) bool {
	for _, b := range l.Blocks {
		if b.BlockID == id {
			return true
		}
	}
	return false
}

func nz(f float64) float64 {
	if f == 0 {
		return 1
	}
	return f
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (w *Window) mark(x, y int) {
	x -= w.Area.X
	y -= w.Area.Y
	if x >= 0 && y >= 0 && x < w.Area.W && y < w.Area.H {
		w.Sep[y*w.Area.W+x] = true
	}
}

// IsSep reports whether (x, y) is a separator cell.
func (w *Window) IsSep(x, y int) bool {
	x -= w.Area.X
	y -= w.Area.Y
	return x >= 0 && y >= 0 && x < w.Area.W && y < w.Area.H && w.Sep[y*w.Area.W+x]
}

// tile lays out n in the edges [x0,x1) x [y0,y1), relative to area.
// Siblings share each boundary, so panes and separators always tile the
// area exactly. A pane leaves its last column and row for a separator
// unless it touches the area's edge.
func (w *Window) tile(n *rexapi.Node, area Rect, x0, y0, x1, y1, layer int) {
	if n == nil {
		return
	}
	if n.Split == nil {
		right, bottom := x1 < area.W, y1 < area.H
		pw, ph := x1-x0-boolInt(right), y1-y0-boolInt(bottom)
		if pw < 1 {
			pw = 1
		}
		if ph < 1 {
			ph = 1
		}
		r := Rect{area.X + x0, area.Y + y0, pw, ph}
		w.Panes = append(w.Panes, Pane{BlockID: n.BlockID, Rect: r, Layer: layer})
		if right {
			for y := y0; y < y1; y++ {
				w.mark(area.X+x1-1, area.Y+y)
			}
		}
		if bottom {
			for x := x0; x < x1; x++ {
				w.mark(area.X+x, area.Y+y1-1)
			}
		}
		return
	}
	s := n.Split
	before := firstLeaf(s.Before, s.Direction, true)
	after := firstLeaf(s.After, s.Direction, false)
	if s.Direction == "vertical" {
		b := clampEdge(edge(s.After.Rect[1], area.H), y0, y1)
		w.Borders = append(w.Borders, Border{
			Pos: area.Y + b - 1, From: area.X + x0, To: area.X + x1,
			Before: before, After: after, Start: area.Y + y0, Size: y1 - y0,
		})
		w.tile(s.Before, area, x0, y0, x1, b, layer)
		w.tile(s.After, area, x0, b, x1, y1, layer)
		return
	}
	b := clampEdge(edge(s.After.Rect[0], area.W), x0, x1)
	w.Borders = append(w.Borders, Border{
		Vertical: true,
		Pos:      area.X + b - 1, From: area.Y + y0, To: area.Y + y1,
		Before: before, After: after, Start: area.X + x0, Size: x1 - x0,
	})
	w.tile(s.Before, area, x0, y0, b, y1, layer)
	w.tile(s.After, area, b, y0, x1, y1, layer)
}

// clampEdge keeps a split boundary where both sides get at least one cell
// (the before side also needs its separator).
func clampEdge(b, lo, hi int) int {
	if b > hi-1 {
		b = hi - 1
	}
	if b < lo+2 {
		b = lo + 2
	}
	if b > hi {
		b = hi
	}
	return b
}

// firstLeaf picks a block on the side of a split nearest the border.
func firstLeaf(n *rexapi.Node, dir string, last bool) string {
	for n != nil && n.Split != nil {
		if n.Split.Direction == dir && last {
			n = n.Split.After
		} else {
			n = n.Split.Before
		}
	}
	if n == nil {
		return ""
	}
	return n.BlockID
}

// BorderAt finds the split border under (x, y).
func (w *Window) BorderAt(x, y int) *Border {
	for i := range w.Borders {
		b := &w.Borders[i]
		if b.Vertical && x == b.Pos && y >= b.From && y < b.To {
			return b
		}
		if !b.Vertical && y == b.Pos && x >= b.From && x < b.To {
			return b
		}
	}
	return nil
}

// PaneAt finds the frontmost pane under (x, y).
func (w *Window) PaneAt(x, y int) *Pane {
	for i := len(w.Panes) - 1; i >= 0; i-- {
		p := &w.Panes[i]
		r := p.Rect
		if p.Floating {
			r = p.Frame
		}
		if r.Contains(x, y) {
			return p
		}
	}
	return nil
}

// Find returns the placed pane for a block.
func (w *Window) Find(id string) *Pane {
	for i := range w.Panes {
		if w.Panes[i].BlockID == id {
			return &w.Panes[i]
		}
	}
	return nil
}
