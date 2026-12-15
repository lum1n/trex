package screen

import (
	"strings"
	"testing"
)

func TestFrameDiff(t *testing.T) {
	var r Renderer
	g := NewGrid(10, 2)
	g.Text(0, 0, 10, "ab", Style{FG: Palette(4)})
	first := string(r.Frame(g, Cursor{}))
	if !strings.Contains(first, "ab") || !strings.Contains(first, ";34m") {
		t.Fatalf("first frame %q", first)
	}
	// Same frame: nothing but cursor bookkeeping.
	if again := string(r.Frame(g, Cursor{})); strings.Contains(again, "ab") {
		t.Fatalf("unchanged frame redrew cells: %q", again)
	}
	// Dim the cells: they must be sent again with faint.
	for i := range g.Cells {
		g.Cells[i].Style.Attrs |= Faint
	}
	dim := string(r.Frame(g, Cursor{}))
	if !strings.Contains(dim, "\x1b[0;2;34mab") {
		t.Fatalf("dim frame %q", dim)
	}
}

func TestWideCells(t *testing.T) {
	g := NewGrid(4, 1)
	g.Set(0, 0, Cell{Text: "日", Width: 2})
	g.Set(1, 0, Cell{Text: "x", Width: 1}) // overwrites the wide char's tail
	if g.Cells[0].Width != 1 || g.Cells[0].Text != "" || g.Cells[1].Text != "x" {
		t.Fatalf("cells %+v", g.Cells)
	}
	g.Set(3, 0, Cell{Text: "日", Width: 2}) // doesn't fit at the edge
	if g.Cells[3].Width != 1 || g.Cells[3].Text != "" {
		t.Fatalf("edge %+v", g.Cells[3])
	}
}
