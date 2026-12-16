package pane

import (
	"testing"

	"go.mitchellh.com/libghostty"
)

func testPane(t *testing.T) *Pane {
	t.Helper()
	term, err := libghostty.NewTerminal(libghostty.WithSize(80, 24))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(term.Close)
	return &Pane{term: term}
}

func TestEncodeKey(t *testing.T) {
	p := testPane(t)
	if got := string(p.EncodeKey(KeyEvent{Code: "key_a", Text: "a", Unshifted: 'a'})); got != "a" {
		t.Errorf("a: %q", got)
	}
	if got := string(p.EncodeKey(KeyEvent{Code: "key_c", Mods: 2, Unshifted: 'c'})); got != "\x03" {
		t.Errorf("ctrl+c: %q", got)
	}
	up := KeyEvent{Code: "arrow_up"}
	if got := string(p.EncodeKey(up)); got != "\x1b[A" {
		t.Errorf("up: %q", got)
	}
	// The program asked for application cursor keys.
	p.term.VTWrite([]byte("\x1b[?1h"))
	if got := string(p.EncodeKey(up)); got != "\x1bOA" {
		t.Errorf("up in application mode: %q", got)
	}
}

func TestEncodePaste(t *testing.T) {
	p := testPane(t)
	if got := string(p.EncodePaste("ls\npwd")); got != "ls\rpwd" {
		t.Errorf("plain: %q", got)
	}
	p.term.VTWrite([]byte("\x1b[?2004h"))
	if got := string(p.EncodePaste("ls\n")); got != "\x1b[200~ls\n\x1b[201~" {
		t.Errorf("bracketed: %q", got)
	}
}
