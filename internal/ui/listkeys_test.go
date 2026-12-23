package ui

import (
	"testing"

	"trex/internal/actions"
	"trex/internal/hosts"
	"trex/internal/input"
	"trex/internal/rexapi"
)

func ctrlKey(r rune) input.Key    { return input.Key{Mods: input.Ctrl, Unshifted: r} }
func namedKey(n string) input.Key { return input.Key{Name: n} }
func textKey(s string) input.Key {
	return input.Key{Text: s, Unshifted: []rune(s)[0]}
}

// listApp is an app 30 rows high, so a page is 9 rows, with a keymap that
// has a sequence of the user's own on ctrl+j.
func listApp() *App {
	a := New(&rexapi.Client{}, Options{Layout: "tabs"})
	a.W, a.H = 100, 30
	a.sessionID = "l1"
	a.view = popupView("window:1", "block:a", "", "logs")
	a.km = actions.NewKeymap(&actions.KeymapResult{Bindings: append(actions.Defaults(),
		actions.Binding{Keys: []string{"ctrl+j", "x"}, Action: "pane.close"})})
	return a
}

func testPalette(a *App) *palette {
	p := &palette{items: paletteItems(a.km)}
	p.filter()
	a.overlay = p
	return p
}

func TestListsKeepCtrlMotionsOverSequences(t *testing.T) {
	a := listApp()
	p := testPalette(a)
	a.handleKey(ctrlKey('j'))
	if p.sel != 1 || len(a.prefix) != 0 {
		t.Fatalf("palette: sel %d, prefix %v", p.sel, a.prefix)
	}
	// The prefix still reaches the bindings over a list.
	a.handleKey(ctrlKey('b'))
	if len(a.prefix) != 1 || p.sel != 1 {
		t.Fatalf("prefix: sel %d, prefix %v", p.sel, a.prefix)
	}
	a.prefix, a.prefixRaw = nil, nil

	sw, _, _, _ := testSwitcher()
	sw.filter()
	a.overlay = sw
	a.handleKey(ctrlKey('j'))
	if s := sw.selected(); s == nil || s.info.SessionID != "s1" || len(a.prefix) != 0 {
		t.Fatalf("switcher: %+v, prefix %v", s, a.prefix)
	}
	// Other overlays and the bare pane leave ctrl+j to the binding.
	for _, o := range []overlay{&hintMode{}, nil} {
		a.overlay = o
		a.handleKey(ctrlKey('j'))
		if len(a.prefix) != 1 {
			t.Errorf("%T swallowed the sequence", o)
		}
		a.prefix, a.prefixRaw = nil, nil
	}
}

func TestPaletteMotions(t *testing.T) {
	a := listApp()
	p := testPalette(a)
	last := len(p.rows) - 1
	page := pageStep(a)
	if page != 9 || last < 2*page {
		t.Fatalf("page %d, %d rows", page, last+1)
	}
	for _, c := range []struct {
		key  input.Key
		want int
	}{
		{namedKey("up"), 0},
		{namedKey("pageup"), 0},
		{namedKey("pagedown"), page},
		{ctrlKey('f'), 2 * page},
		{ctrlKey('b'), page},
		{namedKey("end"), last},
		{namedKey("down"), last},
		{namedKey("pagedown"), last},
		{ctrlKey('k'), last - 1},
		{namedKey("home"), 0},
	} {
		p.key(a, c.key)
		if p.sel != c.want {
			t.Fatalf("%+v: sel %d, want %d", c.key, p.sel, c.want)
		}
	}
	// Nothing matches: every motion and enter are harmless.
	p.key(a, textKey("§"))
	if len(p.rows) != 0 {
		t.Fatalf("%d rows match", len(p.rows))
	}
	for _, n := range []string{"down", "pagedown", "end", "up", "enter"} {
		p.key(a, namedKey(n))
		if p.sel != 0 || a.overlay != p {
			t.Fatalf("%s on an empty list: sel %d, overlay %T", n, p.sel, a.overlay)
		}
	}
	p.key(a, namedKey("backspace"))
	if len(p.rows) != last+1 {
		t.Fatalf("backspace: %d rows", len(p.rows))
	}
}

func TestPaletteChoose(t *testing.T) {
	a := listApp()
	p := testPalette(a)
	pick := func(needsArgs bool, name string) *palItem {
		t.Helper()
		for i, r := range p.rows {
			if r.it.needsArgs == needsArgs && (name == "" || r.it.name == name) {
				p.sel = i
				return r.it
			}
		}
		t.Fatalf("no action %q with needsArgs %v", name, needsArgs)
		return nil
	}
	pick(false, "window.sync")
	p.key(a, namedKey("enter"))
	if a.overlay != nil || !a.syncOn() {
		t.Fatalf("overlay %T, sync %v", a.overlay, a.syncOn())
	}
	// An action that can't run without arguments goes to the prompt.
	a.overlay = p
	it := pick(true, "")
	p.key(a, namedKey("enter"))
	pr, ok := a.overlay.(*prompt)
	if !ok || pr.label != ":" || string(pr.text) != it.command+" " {
		t.Fatalf("overlay %+v", a.overlay)
	}
}

// openTestSwitcher puts testSwitcher's sessions over a's session.
func openTestSwitcher() (*App, *switcher) {
	a := listApp()
	a.hostKey = "local"
	sw, _, _, _ := testSwitcher()
	sw.filter()
	a.overlay = sw
	return a, sw
}

func TestSwitcherMotionsSkipHeaders(t *testing.T) {
	a, sw := openTestSwitcher()
	for _, c := range []struct{ key, want string }{
		{"end", "s2"},
		{"home", "l1"},
		{"pagedown", "s2"},
		{"pageup", "l1"},
		{"pageup", "l1"},
	} {
		sw.key(a, namedKey(c.key))
		if _, id := sw.selectedKey(); id != c.want {
			t.Fatalf("%s selected %q, want %q", c.key, id, c.want)
		}
	}
	// End skips the note of an unreachable last host.
	attic := sw.host("host:2")
	sw.hosts = []*swHost{sw.host("local"), attic}
	sw.rebuild()
	sw.filter()
	sw.key(a, namedKey("end"))
	if _, id := sw.selectedKey(); id != "l1" {
		t.Fatalf("end selected %q over attic's note", id)
	}
}

func TestSwitcherCyclesWindows(t *testing.T) {
	a, sw := openTestSwitcher()
	s := sw.selected()
	for _, c := range []struct {
		key  input.Key
		want int
	}{
		{ctrlKey('l'), 1},
		{namedKey("tab"), 0},
		{ctrlKey('h'), 1},
		{input.Key{Name: "tab", Mods: input.Shift}, 0},
		{namedKey("left"), 1},
		{namedKey("right"), 0},
	} {
		sw.key(a, c.key)
		if s.win != c.want {
			t.Fatalf("%+v: window %d, want %d", c.key, s.win, c.want)
		}
	}
	// A session whose view hasn't loaded has no windows to move through.
	sw.selectSession("host:1", "s1")
	sw.key(a, namedKey("right"))
	if s := sw.selected(); s.win != 0 {
		t.Fatalf("window %d without a view", s.win)
	}
}

func TestSwitcherQueryKeepsSelection(t *testing.T) {
	a, sw := openTestSwitcher()
	sw.key(a, textKey("b"))
	if _, id := sw.selectedKey(); id != "s1" {
		t.Fatalf("b selected %q", id)
	}
	// Clearing the filter stays on what it found.
	sw.key(a, namedKey("backspace"))
	if h, id := sw.selectedKey(); h != "host:1" || id != "s1" || len(sw.query) != 0 {
		t.Fatalf("cleared: %s %s", h, id)
	}
	// So does a list that arrives for a host above the selection.
	local := sw.host("local")
	sw.setSessions(a, local, append([]*swSession{
		{info: rexapi.SessionInfo{SessionID: "l0", Label: "notes"}, host: local},
	}, sw.byHost["local"]...))
	if h, id := sw.selectedKey(); h != "host:1" || id != "s1" || len(sw.sessions) != 4 {
		t.Fatalf("after a load: %s %s, %d sessions", h, id, len(sw.sessions))
	}
}

func TestSwitcherKillAndRenameNameTheHost(t *testing.T) {
	a, sw := openTestSwitcher()
	sw.selectSession("host:1", "s1")
	sw.key(a, ctrlKey('x'))
	if p, ok := a.overlay.(*prompt); !ok || !p.single || p.label != "kill-session studio:build? (y/n) " {
		t.Fatalf("kill: %+v", a.overlay)
	}
	a.overlay = sw
	sw.key(a, ctrlKey('r'))
	if p, ok := a.overlay.(*prompt); !ok || string(p.text) != "build" {
		t.Fatalf("rename: %+v", a.overlay)
	}
	// With no session selected neither does anything.
	a.overlay = sw
	sw.query = []rune("zeta")
	sw.refilter(a)
	for _, r := range "xr" {
		sw.key(a, ctrlKey(r))
		if a.overlay != sw {
			t.Fatalf("ctrl+%c without a session opened %T", r, a.overlay)
		}
	}
}

func TestSwitcherSyncHosts(t *testing.T) {
	a := listApp()
	a.hosts = hosts.New(rexapi.Server{}, "me", nil, nil) // not started: only the local entry
	a.hostKey, a.hostLabel = "host:9", "studio"
	sw := &switcher{byHost: map[string][]*swSession{"host:9": {{}}, "host:gone": {{}}}}
	sw.syncHosts(a)
	// The current host isn't in the list yet: it goes after the local one.
	if len(sw.hosts) != 2 || !sw.hosts[0].local || sw.hosts[0].current ||
		sw.hosts[1].label != "studio" || !sw.hosts[1].current || sw.hosts[1].local {
		t.Fatalf("hosts %+v", sw.hosts)
	}
	if len(sw.byHost) != 1 || sw.byHost["host:9"] == nil {
		t.Fatalf("sessions kept for %v", sw.byHost)
	}
	// Reading the list again keeps what is known about a host.
	studio := sw.hosts[1]
	studio.loaded = true
	sw.syncHosts(a)
	if sw.hosts[1] != studio || !studio.loaded {
		t.Fatalf("host replaced: %+v", sw.hosts[1])
	}
}
