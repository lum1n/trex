package ui

import (
	"testing"

	"trex/internal/layout"
	"trex/internal/screen"
)

func TestParseOnOff(t *testing.T) {
	for in, want := range map[string]bool{"1": true, "on": true, " ON ": true, "0": false, "off": false} {
		if v, ok := parseOnOff(in); !ok || v != want {
			t.Errorf("parseOnOff(%q) = %v, %v; want %v", in, v, ok, want)
		}
	}
	for _, in := range []string{"", "maybe"} {
		if _, ok := parseOnOff(in); ok {
			t.Errorf("parseOnOff(%q) ok", in)
		}
	}
}

func TestInitialDim(t *testing.T) {
	t.Setenv("TREX_DIM", "")
	if initialDim() {
		t.Error("dim on by default")
	}
	t.Setenv("TREX_DIM", "1")
	if !initialDim() {
		t.Error("TREX_DIM=1 didn't turn dim on")
	}
}

func TestDimPane(t *testing.T) {
	a := &App{}
	if a.dimPane("b", "a") {
		t.Error("dims with dim off")
	}
	a.dim = true
	if !a.dimPane("b", "a") {
		t.Error("doesn't dim an inactive pane")
	}
	if a.dimPane("a", "a") {
		t.Error("dims the focused pane")
	}
	a.copy = &copyMode{block: "b"}
	if a.dimPane("b", "a") {
		t.Error("dims a pane in copy mode")
	}
	a.copy = nil
	for _, o := range []overlay{&displayPanes{}, &switcher{}, &picker{}} {
		a.overlay = o
		if a.dimPane("b", "a") {
			t.Errorf("dims under %T", o)
		}
	}
	a.overlay = &prompt{}
	if !a.dimPane("b", "a") {
		t.Error("doesn't dim under the command prompt")
	}
}

func TestDimRect(t *testing.T) {
	g := screen.NewGrid(4, 2)
	g.Set(1, 0, screen.Cell{Text: "x", Width: 1, Style: screen.Style{FG: screen.Palette(2), Attrs: screen.Bold}})
	dimRect(g, layout.Rect{X: 1, Y: 0, W: 2, H: 1})
	c := g.At(1, 0)
	if c.Style.Attrs&screen.Faint == 0 || c.Style.Attrs&screen.Bold != 0 || c.Style.FG != screen.Palette(2) {
		t.Errorf("dimmed cell style = %+v", c.Style)
	}
	if g.At(0, 0).Style.Attrs&screen.Faint != 0 || g.At(1, 1).Style.Attrs&screen.Faint != 0 {
		t.Error("dimmed outside the rect")
	}
}
