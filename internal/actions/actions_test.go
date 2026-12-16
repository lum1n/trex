package actions

import (
	"strings"
	"testing"

	"trex/internal/input"
)

func key(t *testing.T, s string) input.Key {
	t.Helper()
	var d input.Decoder
	evs := append(d.Feed([]byte(s)), d.Flush()...)
	if len(evs) != 1 {
		t.Fatalf("%q: %d events", s, len(evs))
	}
	return *evs[0].(*input.Key)
}

func TestSequence(t *testing.T) {
	km := Fallback()
	res, _, _, m := km.Lookup("", nil, key(t, "\x02"))
	if res != Partial || m != "ctrl+b" {
		t.Fatalf("ctrl+b: %v %q", res, m)
	}
	res, bd, _, _ := km.Lookup("", []string{m}, key(t, "%"))
	if res != Run || bd.Action != "pane.split" || string(bd.Args) != `{"direction":"right"}` {
		t.Fatalf("%%: %v %+v", res, bd)
	}
	res, bd, _, _ = km.Lookup("", []string{m}, key(t, "\x1b[1;5A"))
	if res != Run || bd.Action != "pane.resize" {
		t.Fatalf("ctrl+up: %v %+v", res, bd)
	}
	res, bd, _, _ = km.Lookup("", []string{m}, key(t, "R"))
	if res != Run || bd.Action != "client.mode.enter" {
		t.Fatalf("R: %v %+v", res, bd)
	}
	res, bd, _, _ = km.Lookup("", []string{m}, key(t, "`"))
	if res != Run || bd.Action != "pane.popup" {
		t.Fatalf("`: %v %+v", res, bd)
	}
	res, bd, _, _ = km.Lookup("", []string{m}, key(t, "/"))
	if res != Run || bd.Action != "client.search_all" {
		t.Fatalf("/: %v %+v", res, bd)
	}
	res, bd, _, _ = km.Lookup("", []string{m}, key(t, "e"))
	if res != Run || bd.Action != "pane.edit_scrollback" {
		t.Fatalf("e: %v %+v", res, bd)
	}
	if res, _, _, _ := km.Lookup("", nil, key(t, "a")); res != None {
		t.Fatalf("a: %v", res)
	}
	if res, _, _, _ := km.Lookup("", []string{m}, key(t, "y")); res != None {
		t.Fatalf("unbound after prefix: %v", res)
	}
}

func TestMode(t *testing.T) {
	km := Fallback()
	res, bd, _, _ := km.Lookup("resize", nil, key(t, "\x1b[D"))
	if res != Run || bd.Action != "pane.resize" {
		t.Fatalf("left in resize: %v %+v", res, bd)
	}
	// Outside the mode's keys, root bindings still work (mode not exclusive).
	res, _, _, _ = km.Lookup("resize", nil, key(t, "\x02"))
	if res != Partial {
		t.Fatalf("ctrl+b in resize: %v", res)
	}
}

func TestHintsBinding(t *testing.T) {
	km := Fallback()
	res, bd, _, _ := km.Lookup("", []string{Prefix}, key(t, "u"))
	if res != Run || bd.Action != "client.hints" {
		t.Fatalf("ctrl+b u: %v %+v", res, bd)
	}
}

func TestPaletteKey(t *testing.T) {
	km := Fallback()
	res, bd, _, _ := km.Lookup("", []string{"ctrl+b"}, key(t, " "))
	if res != Run || bd.Action != "client.palette" {
		t.Fatalf("space: %v %+v", res, bd)
	}
}

func TestKeyFor(t *testing.T) {
	km := Fallback()
	if b := km.KeyFor("pane.close"); b == nil || strings.Join(b.Keys, " ") != "ctrl+b x" {
		t.Fatalf("pane.close: %+v", b)
	}
	// A binding outside modes wins over one in a mode.
	if b := km.KeyFor("pane.resize"); b == nil || b.Mode != "" {
		t.Fatalf("pane.resize: %+v", b)
	}
	if b := km.KeyFor("client.mode.exit"); b == nil || b.Mode != "resize" {
		t.Fatalf("client.mode.exit: %+v", b)
	}
	if b := km.KeyFor("pane.float"); b != nil {
		t.Fatalf("pane.float is unbound: %+v", b)
	}
}

func TestNeedsArgs(t *testing.T) {
	for name, want := range map[string]bool{
		"pane.split": false, "pane.focus": true, "window.select": true,
		"client.mode.enter": true, "client.palette": false,
	} {
		if got := Find(name).NeedsArgs(); got != want {
			t.Errorf("%s: got %v want %v", name, got, want)
		}
	}
}

func TestWindowMoveKeys(t *testing.T) {
	km := Fallback()
	for k, dir := range map[string]string{"<": "left", ">": "right"} {
		res, bd, _, _ := km.Lookup("", []string{"ctrl+b"}, key(t, k))
		if res != Run || bd.Action != "window.move" || string(bd.Args) != `{"direction":"`+dir+`"}` {
			t.Fatalf("%s: %v %+v", k, res, bd)
		}
	}
}
