package ui

import (
	"os"
	"strings"
	"testing"

	"trex/internal/hints"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

func hintApp(t *testing.T) (*App, *hintMode) {
	t.Helper()
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { null.Close() })
	a := New(&rexapi.Client{}, Options{})
	a.out = null // copying writes OSC 52
	h := &hintMode{block: "b", targets: []hintTarget{
		{Match: hints.Match{Kind: hints.URL, Text: "https://a.example"}, row: 0, col0: 2, col1: 19, label: "f"},
		{Match: hints.Match{Kind: hints.SHA, Text: "dd4795d"}, row: 1, col0: 0, col1: 7, label: "ja"},
		{Match: hints.Match{Kind: hints.IP, Text: "10.0.0.2"}, row: 2, col0: 0, col1: 8, label: "js"},
	}}
	a.overlay = h
	return a, h
}

func TestHintKeys(t *testing.T) {
	bs, esc := namedKey("backspace"), namedKey("esc")
	for _, c := range []struct {
		name string
		keys []input.Key
		copy string
		open bool // hint mode is still on
	}{
		{"one letter", []input.Key{textKey("f")}, "https://a.example", false},
		{"half a label", []input.Key{textKey("j")}, "", true},
		{"two letters", []input.Key{textKey("j"), textKey("s")}, "10.0.0.2", false},
		{"no such label", []input.Key{textKey("j"), textKey("x")}, "", false},
		{"backspace takes a letter back", []input.Key{textKey("j"), bs, textKey("f")}, "https://a.example", false},
		{"backspace with nothing typed", []input.Key{bs}, "", false},
		{"backspace forgets upper case", []input.Key{textKey("J"), bs, textKey("f")}, "https://a.example", false},
		{"nothing opens a hash", []input.Key{textKey("J"), textKey("A")}, "dd4795d", false},
		{"esc", []input.Key{textKey("j"), esc}, "", false},
		{"other keys are swallowed", []input.Key{textKey("1"), namedKey("up"), {Text: "f", Unshifted: 'f', Mods: input.Alt}}, "", true},
	} {
		a, h := hintApp(t)
		for _, k := range c.keys {
			if !h.key(a, k) {
				t.Errorf("%s: %+v fell through to the pane", c.name, k)
			}
		}
		if a.paste != c.copy || (a.overlay != nil) != c.open {
			t.Errorf("%s: copied %q, still on %v", c.name, a.paste, a.overlay != nil)
		}
	}
}

func TestHintLabelsNarrow(t *testing.T) {
	a, h := hintApp(t)
	lw := &layout.Window{Panes: []layout.Pane{{BlockID: "b", Rect: layout.Rect{X: 1, Y: 1, W: 20, H: 2}}}}
	draw := func() []string {
		g := screen.NewGrid(24, 5)
		for y := range 5 {
			g.Text(0, y, 24, strings.Repeat(".", 24), screen.Style{})
		}
		h.drawOver(a, g, lw)
		var rows []string
		for y := range 5 {
			rows = append(rows, strings.TrimRight(gridRow(g, y), "."))
		}
		return rows
	}
	// The third match is below the pane's two rows, so it isn't drawn.
	if got := strings.Join(draw(), "|"); got != "|...f|.ja||" {
		t.Fatalf("labels %q", got)
	}
	// Typing drops the labels that no longer match, and upper case shows.
	h.key(a, textKey("J"))
	if got := strings.Join(draw(), "|"); got != "||.A||" {
		t.Fatalf("after J: %q", got)
	}
}
