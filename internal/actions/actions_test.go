package actions

import (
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
