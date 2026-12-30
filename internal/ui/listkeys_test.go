package ui

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"trex/internal/actions"
	"trex/internal/hints"
	"trex/internal/input"
	"trex/internal/rexapi"
)

func typed(s string) input.Key { return input.Key{Text: s, Unshifted: []rune(strings.ToLower(s))[0]} }

func ctrlKey(r rune) input.Key { return input.Key{Mods: input.Ctrl, Unshifted: r} }

func named(s string) input.Key { return input.Key{Name: s} }

func testPalette(titles ...string) *palette {
	p := &palette{}
	for _, t := range titles {
		p.items = append(p.items, palItem{name: strings.ToLower(t), title: t, command: strings.ToLower(t)})
	}
	p.filter()
	return p
}

func TestPaletteMotions(t *testing.T) {
	p := testPalette("a", "b", "c", "d", "e", "f", "g", "h")
	// The area is 9 rows without the status line, so a page is 3.
	a := &App{W: 80, H: 10, overlay: p}
	for i, c := range []struct {
		k    input.Key
		want int
	}{
		{named("up"), 0},
		{named("down"), 1},
		{ctrlKey('j'), 2},
		{ctrlKey('n'), 3},
		{ctrlKey('k'), 2},
		{ctrlKey('p'), 1},
		{named("pagedown"), 4},
		{ctrlKey('f'), 7},
		{named("pagedown"), 7},
		{named("down"), 7},
		{named("pageup"), 4},
		{ctrlKey('b'), 1},
		{ctrlKey('b'), 0},
		{named("end"), 7},
		{named("home"), 0},
	} {
		p.key(a, c.k)
		if p.sel != c.want {
			t.Fatalf("step %d, %+v: selected %d, want %d", i, c.k, p.sel, c.want)
		}
	}
}

func TestPaletteMotionsWithNoMatches(t *testing.T) {
	p := testPalette("alpha")
	a := &App{W: 80, H: 10, overlay: p}
	p.key(a, typed("z"))
	if len(p.rows) != 0 {
		t.Fatalf("rows %+v", p.rows)
	}
	for _, k := range []input.Key{named("up"), named("down"), named("pageup"), named("pagedown"), named("home"), named("end"), named("enter")} {
		p.key(a, k)
		if p.sel != 0 || a.overlay != p {
			t.Fatalf("%s: selected %d, overlay %v", k.Name, p.sel, a.overlay)
		}
	}
	p.key(a, named("backspace"))
	if len(p.query) != 0 || len(p.rows) != 1 {
		t.Fatalf("after backspace: query %q, %d rows", string(p.query), len(p.rows))
	}
}

func TestPaletteChoose(t *testing.T) {
	p := testPalette("Sync")
	p.items[0].name = "window.sync"
	a := &App{overlay: p, view: &rexapi.View{ActiveWindowID: "window:1", Windows: []rexapi.Window{*syncWindow("a")}}}
	p.key(a, named("enter"))
	if a.overlay != nil || !a.syncOn() {
		t.Fatalf("enter: overlay %v, sync %v", a.overlay, a.syncOn())
	}
	// An action that needs arguments goes to the command prompt instead.
	p = testPalette("Select Window")
	p.items[0].command, p.items[0].needsArgs = "select-window", true
	a.overlay = p
	p.key(a, named("enter"))
	pr, ok := a.overlay.(*prompt)
	if !ok || pr.label != ":" || string(pr.text) != "select-window " || pr.pos != len(pr.text) {
		t.Fatalf("prompt: %+v", a.overlay)
	}
}

// A binding of your own that starts a sequence on a ctrl-letter motion
// must not swallow it in a filtered list; the prefix still works there.
func TestListMotionsBeatSequenceBindings(t *testing.T) {
	km := actions.NewKeymap(&actions.KeymapResult{Bindings: []actions.Binding{
		{Keys: []string{"ctrl+j", "x"}, Action: "window.sync"},
		{Keys: []string{"ctrl+b", "x"}, Action: "window.sync"},
	}})
	p := testPalette("a", "b")
	a := &App{W: 80, H: 10, km: km, overlay: p}
	a.handleKey(ctrlKey('j'))
	if p.sel != 1 || len(a.prefix) != 0 {
		t.Fatalf("palette: selected %d, prefix %v", p.sel, a.prefix)
	}
	a.handleKey(ctrlKey('b'))
	if len(a.prefix) != 1 {
		t.Fatalf("the prefix didn't start a sequence: %v", a.prefix)
	}

	sw, _, _, _ := testSwitcher()
	sw.filter()
	a = &App{W: 80, H: 10, km: km, overlay: sw}
	a.handleKey(ctrlKey('j'))
	if s := sw.selected(); s == nil || s.info.SessionID != "s1" || len(a.prefix) != 0 {
		t.Fatalf("switcher: selected %+v, prefix %v", s, a.prefix)
	}

	// Without a list open the binding gets the key.
	a = &App{km: km}
	a.handleKey(ctrlKey('j'))
	if len(a.prefix) != 1 {
		t.Fatalf("no list: prefix %v", a.prefix)
	}
}

func TestSwitcherMotionsSkipHeaders(t *testing.T) {
	sw, _, _, _ := testSwitcher()
	sw.filter()
	// Rows: header, work, header, note, header, build, work.
	a := &App{W: 80, H: 10, overlay: sw}
	for i, c := range []struct {
		k    input.Key
		want int
	}{
		{named("end"), 6},
		{named("home"), 1},
		{named("pagedown"), 6},
		{named("pageup"), 1},
		{ctrlKey('n'), 5},
		{ctrlKey('p'), 1},
	} {
		sw.key(a, c.k)
		if sw.sel != c.want {
			t.Fatalf("step %d, %+v: selected %d, want %d", i, c.k, sw.sel, c.want)
		}
	}
}

func TestSwitcherPicksWindows(t *testing.T) {
	sw, _, _, _ := testSwitcher()
	sw.filter()
	a := &App{overlay: sw, view: &rexapi.View{Windows: []rexapi.Window{{WindowID: "1"}, {WindowID: "2"}, {WindowID: "3"}}}}
	s := sw.selected()
	for i, c := range []struct {
		k    input.Key
		want int
	}{
		{ctrlKey('l'), 1},
		{named("right"), 2},
		{named("tab"), 0}, // wraps
		{ctrlKey('h'), 2},
		{named("left"), 1},
		{input.Key{Name: "tab", Mods: input.Shift}, 0},
	} {
		sw.key(a, c.k)
		if s.win != c.want {
			t.Fatalf("step %d, %+v: window %d, want %d", i, c.k, s.win, c.want)
		}
	}
	// A session whose view hasn't arrived has no windows to pick.
	sw.key(a, named("end"))
	sw.key(a, named("right"))
	if s := sw.selected(); s.info.SessionID != "s2" || s.win != 0 {
		t.Fatalf("without a view: %+v", s)
	}
}

func TestSwitcherKillNamesTheHost(t *testing.T) {
	sw, _, _, _ := testSwitcher()
	sw.filter()
	a := &App{overlay: sw}
	sw.selectSession("host:1", "s1")
	sw.key(a, ctrlKey('x'))
	p, ok := a.overlay.(*prompt)
	if !ok || !p.single || p.label != "kill-session studio:build? (y/n) " {
		t.Fatalf("prompt: %+v", a.overlay)
	}
}

func hintApp(t *testing.T) (*App, *hintMode) {
	t.Helper()
	h := &hintMode{targets: []hintTarget{
		{Match: hints.Match{Kind: hints.SHA, Text: "d57453b"}, label: "a"},
		{Match: hints.Match{Kind: hints.URL, Text: "https://example.com"}, label: "sa"},
		{Match: hints.Match{Kind: hints.SHA, Text: "dd4795d"}, label: "sd"},
	}}
	out, err := os.Create(filepath.Join(t.TempDir(), "tty"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	return &App{overlay: h, out: out}, h
}

func TestHintKeysCopy(t *testing.T) {
	a, h := hintApp(t)
	h.key(a, typed("s"))
	if a.overlay != h || a.paste != "" {
		t.Fatal("half a label picked something")
	}
	h.key(a, typed("a"))
	if a.overlay != nil || a.paste != "https://example.com" {
		t.Fatalf("copied %q, overlay %v", a.paste, a.overlay)
	}
	out, err := os.ReadFile(a.out.Name())
	if err != nil {
		t.Fatal(err)
	}
	if want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("https://example.com")) + "\x1b\\"; string(out) != want {
		t.Fatalf("wrote %q, want %q", out, want)
	}

	// Nothing opens a hash, so its upper-case label copies it too.
	a, h = hintApp(t)
	h.key(a, typed("A"))
	if a.overlay != nil || a.paste != "d57453b" {
		t.Fatalf("open a hash: copied %q", a.paste)
	}
}

func TestHintKeysBackspaceAndCancel(t *testing.T) {
	a, h := hintApp(t)
	h.key(a, typed("S"))
	if !h.open || h.typed != "s" {
		t.Fatalf("upper case: %+v", h)
	}
	// Taking the letter back forgets that it was upper case.
	h.key(a, named("backspace"))
	if h.open || h.typed != "" || a.overlay != h {
		t.Fatalf("backspace: %+v", h)
	}
	// Other keys do nothing.
	h.key(a, typed("1"))
	h.key(a, named("up"))
	if h.typed != "" || a.overlay != h {
		t.Fatalf("other keys: %+v", h)
	}
	h.key(a, named("backspace"))
	if a.overlay != nil {
		t.Fatal("backspace with nothing typed should leave")
	}

	a, h = hintApp(t)
	h.key(a, typed("z"))
	if a.overlay != nil || a.paste != "" {
		t.Fatalf("no such label: overlay %v, copied %q", a.overlay, a.paste)
	}
}

// The selection stays on the first hit while results stream in, until it
// is moved; then it stays on the hit it was moved to.
func TestSearchAllKeepsMovedSelection(t *testing.T) {
	sa := &searchAll{}
	a := &App{W: 80, H: 10, overlay: sa}
	pane := func(n int) searchTarget { return searchTarget{order: [3]int{0, 0, n}} }
	sa.add(pane(2), []textHit{{line: 1}, {line: 2}})
	sa.key(a, named("up")) // already at the top: not a move
	sa.add(pane(1), []textHit{{line: 5}})
	if h := sa.hits[sa.sel]; h.order[2] != 1 {
		t.Fatalf("before moving: on %+v", h)
	}
	sa.key(a, named("end"))
	cur := sa.hits[sa.sel]
	sa.add(pane(0), []textHit{{line: 7}, {line: 8}})
	if sa.hits[sa.sel] != cur || sa.sel != 4 {
		t.Fatalf("after moving: on row %d, %+v", sa.sel, sa.hits[sa.sel])
	}
}
