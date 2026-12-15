package input

import (
	"reflect"
	"testing"
)

func keys(t *testing.T, in string) []Key {
	t.Helper()
	var d Decoder
	evs := d.Feed([]byte(in))
	evs = append(evs, d.Flush()...)
	var out []Key
	for _, e := range evs {
		k, ok := e.(*Key)
		if !ok {
			t.Fatalf("not a key: %#v", e)
		}
		out = append(out, *k)
	}
	return out
}

func TestDecodeKeys(t *testing.T) {
	cases := []struct {
		in        string
		code      string
		mods      Mods
		text      string
		spelling0 string
	}{
		{"a", "key_a", 0, "a", "a"},
		{"A", "key_a", Shift, "A", "shift+a"},
		{"%", "digit_5", Shift, "%", "%"},
		{"\x02", "key_b", Ctrl, "", "ctrl+b"},
		{"\r", "enter", 0, "", "enter"},
		{"\x1b", "escape", 0, "", "esc"},
		{"\x1bx", "key_x", Alt, "x", "alt+x"},
		{"\x1b[A", "arrow_up", 0, "", "up"},
		{"\x1b[1;5A", "arrow_up", Ctrl, "", "ctrl+up"},
		{"\x1b[5~", "page_up", 0, "", "pageup"},
		{"\x1bOP", "f1", 0, "", "f1"},
		{"\x1b[Z", "tab", Shift, "", "shift+tab"},
		{"\x1b[98;5u", "key_b", Ctrl, "", "ctrl+b"},
		{"\x1b[27u", "escape", 0, "", "esc"},
		{"\x1b[13;2u", "enter", Shift, "", "shift+enter"},
		{" ", "space", 0, " ", "space"},
		{"\"", "quote", Shift, "\"", "\""},
		{"é", "unidentified", 0, "é", "é"},
	}
	for _, c := range cases {
		ks := keys(t, c.in)
		if len(ks) != 1 {
			t.Fatalf("%q: got %d keys", c.in, len(ks))
		}
		k := ks[0]
		if k.Code != c.code || k.Mods != c.mods || k.Text != c.text {
			t.Errorf("%q: got code %s mods %s text %q", c.in, k.Code, k.Mods, k.Text)
		}
		if sp := k.Spellings(); len(sp) == 0 || sp[0] != c.spelling0 {
			t.Errorf("%q: spellings %v, want first %q", c.in, sp, c.spelling0)
		}
	}
}

func TestPercentSpellings(t *testing.T) {
	k := keys(t, "%")[0]
	want := []string{"%", "shift+5", "shift+%"}
	if got := k.Spellings(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestCanon(t *testing.T) {
	for in, want := range map[string]string{
		"Ctrl+Shift+Up": "shift+ctrl+up", "ctrl+b": "ctrl+b", "escape": "esc",
		"alt+ctrl+x": "ctrl+alt+x", "C": "c", "page_up": "pageup", "ctrl++": "ctrl++",
	} {
		if got := Canon(in); got != want {
			t.Errorf("Canon(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPasteAndMouse(t *testing.T) {
	var d Decoder
	evs := d.Feed([]byte("\x1b[200~hel"))
	evs = append(evs, d.Feed([]byte("lo\x1b[20"))...)
	evs = append(evs, d.Feed([]byte("1~\x1b[<0;10;5M\x1b[<64;1;1M\x1b[I"))...)
	if len(evs) != 4 {
		t.Fatalf("events %#v", evs)
	}
	if p := evs[0].(*Paste); p.Text != "hello" {
		t.Fatalf("paste %q", p.Text)
	}
	if m := evs[1].(*Mouse); m.X != 9 || m.Y != 4 || m.Button != 0 || m.Action != Press {
		t.Fatalf("mouse %+v", m)
	}
	if m := evs[2].(*Mouse); m.Wheel != -1 {
		t.Fatalf("wheel %+v", m)
	}
	if f := evs[3].(*Focus); !f.In {
		t.Fatal("focus")
	}
}

func TestSplitSequence(t *testing.T) {
	var d Decoder
	if evs := d.Feed([]byte("\x1b[1;")); len(evs) != 0 {
		t.Fatalf("early %#v", evs)
	}
	evs := d.Feed([]byte("5D"))
	if len(evs) != 1 || evs[0].(*Key).Code != "arrow_left" || evs[0].(*Key).Mods != Ctrl {
		t.Fatalf("%#v", evs)
	}
}

func TestOSCReply(t *testing.T) {
	var d Decoder
	evs := d.Feed([]byte("\x1b]11;rgb:1e1e/1e1e/2e2e\x1b"))
	if len(evs) != 0 {
		t.Fatalf("early %#v", evs)
	}
	evs = d.Feed([]byte("\\\x1b]4;1;rgb:ff/00/00\x07a"))
	if len(evs) != 3 {
		t.Fatalf("%#v", evs)
	}
	if o := evs[0].(*OSC); o.Text != "11;rgb:1e1e/1e1e/2e2e" {
		t.Fatalf("osc %q", o.Text)
	}
	if o := evs[1].(*OSC); o.Text != "4;1;rgb:ff/00/00" {
		t.Fatalf("osc %q", o.Text)
	}
}
