package ui

import (
	"encoding/json"
	"strings"
	"testing"

	"trex/internal/actions"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/rexapi"
)

func moveApp(active string, ids ...string) *App {
	v := &rexapi.View{ActiveWindowID: active}
	for _, id := range ids {
		v.Windows = append(v.Windows, rexapi.Window{WindowID: id})
	}
	return &App{api: &rexapi.Client{}, calls: make(chan func(), 64), sessionID: "s", view: v}
}

func order(a *App) string {
	return strings.Join(a.windowOrder(), " ")
}

func TestBeforeFor(t *testing.T) {
	o := []string{"a", "b", "c", "d"}
	for _, c := range []struct {
		id   string
		to   int
		want string
	}{
		{"b", 0, "a"},
		{"a", 1, "c"},
		{"a", 3, ""},
		{"d", 2, "c"},
		{"c", 9, ""},
		{"c", -1, "a"},
	} {
		if got := beforeFor(o, c.id, c.to); got != c.want {
			t.Errorf("%s to %d: %q, want %q", c.id, c.to, got, c.want)
		}
	}
}

func TestWindowMove(t *testing.T) {
	a := moveApp("b", "a", "b", "c")
	move := func(dir string) {
		a.run("window.move", json.RawMessage(`{"direction":"`+dir+`"}`), input.Key{})
	}
	move("right")
	if got := order(a); got != "a c b" {
		t.Fatalf("right: %s", got)
	}
	// Wraps at the end, and a repeat sees the last move at once.
	move("right")
	if got := order(a); got != "b a c" {
		t.Fatalf("right wraps: %s", got)
	}
	move("left")
	if got := order(a); got != "a c b" {
		t.Fatalf("left wraps: %s", got)
	}
	move("left")
	if got := order(a); got != "a b c" {
		t.Fatalf("left: %s", got)
	}
}

func TestMoveWindowCommand(t *testing.T) {
	for _, c := range []struct {
		line, want string
	}{
		{"move-window -R", "a c b d"},
		{"move-window -L", "b a c d"},
		{"swap-window -t -1", "b a c d"},
		{"swapw -t +1", "a c b d"},
		{"move-window -t 3", "a c d b"},
		{"movew -t :0", "b a c d"},
		{"swap-window -t 3", "a d c b"},
		{"swap-window -t 0", "b a c d"},
		{"move-window right", "a c b d"},
	} {
		a := moveApp("b", "a", "b", "c", "d")
		a.runOne(c.line)
		if got := order(a); got != c.want {
			t.Errorf("%s: %s, want %s", c.line, got, c.want)
		}
	}
}

func TestWindowMoveBindings(t *testing.T) {
	if a := actions.Find("window.move"); a == nil || a.Command != "move-window" {
		t.Fatalf("window.move: %+v", a)
	}
	want := map[string]string{"ctrl+b shift+,": `{"direction":"left"}`, "ctrl+b shift+.": `{"direction":"right"}`}
	for _, b := range actions.Defaults() {
		if b.Action == "window.move" {
			k := strings.Join(b.Keys, " ")
			if want[k] != string(b.Args) {
				t.Errorf("%s: %s", k, b.Args)
			}
			delete(want, k)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing: %v", want)
	}
}

func TestDragWindow(t *testing.T) {
	a := moveApp("a", "a", "b", "c")
	a.winSlots = []winSlot{
		{layout.Rect{X: 0, Y: 0, W: 5, H: 1}, "a"},
		{layout.Rect{X: 6, Y: 0, W: 5, H: 1}, "b"},
		{layout.Rect{X: 12, Y: 0, W: 5, H: 1}, "c"},
	}
	// The press is left to the chrome, which focuses the window.
	if a.dragWindow(input.Mouse{X: 1, Action: input.Press}) {
		t.Fatal("press used")
	}
	a.dragWindow(input.Mouse{X: 7, Action: input.Motion})
	a.dragWindow(input.Mouse{X: 14, Action: input.Motion})
	if !a.dropTarget("c") || a.dropTarget("b") {
		t.Fatalf("drop target: %+v", a.tabDrag)
	}
	a.dragWindow(input.Mouse{X: 14, Action: input.Release})
	if got := order(a); got != "b c a" || a.tabDrag != nil {
		t.Fatalf("drop on c: %s %+v", got, a.tabDrag)
	}
	// Dropping back on itself or off the strip does nothing.
	a.dragWindow(input.Mouse{X: 13, Action: input.Press})
	a.dragWindow(input.Mouse{X: 13, Y: 5, Action: input.Motion})
	a.dragWindow(input.Mouse{X: 13, Y: 5, Action: input.Release})
	if got := order(a); got != "b c a" {
		t.Fatalf("drop outside: %s", got)
	}
}
