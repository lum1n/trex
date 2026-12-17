package pane

import (
	"testing"

	"go.mitchellh.com/libghostty"

	"trex/internal/screen"
)

func renderPane(t *testing.T, cols, rows int, vt string) *screen.Grid {
	t.Helper()
	term, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(term.Close)
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rs.Close)
	ri, _ := libghostty.NewRenderStateRowIterator()
	t.Cleanup(ri.Close)
	rc, _ := libghostty.NewRenderStateRowCells()
	t.Cleanup(rc.Close)
	p := &Pane{term: term, rs: rs, ri: ri, rc: rc}
	term.VTWrite([]byte(vt))
	p.refresh()
	return p.cache
}

// Erasing with a background color set fills the erased cells with it, as
// Neovim does to paint its background.
func TestEraseKeepsBackground(t *testing.T) {
	g := renderPane(t, 10, 3,
		"\x1b[48;2;37;37;37m\x1b[2J\x1b[H"+ // ED with an RGB background
			"\x1b[2;1H\x1b[48;5;4mhi\x1b[K") // text, then EL with a palette one
	rgb := screen.RGB(37, 37, 37)
	if c := g.At(5, 0); c.Style.BG != rgb {
		t.Errorf("ED cell background = %+v, want %+v", c.Style.BG, rgb)
	}
	if c := g.At(9, 2); c.Style.BG != rgb {
		t.Errorf("last ED cell background = %+v, want %+v", c.Style.BG, rgb)
	}
	pal := screen.Palette(4)
	if c := g.At(0, 1); c.Text != "h" || c.Style.BG != pal {
		t.Errorf("text cell = %+v, want h on %+v", c, pal)
	}
	if c := g.At(7, 1); c.Style.BG != pal {
		t.Errorf("EL cell background = %+v, want %+v", c.Style.BG, pal)
	}
}
