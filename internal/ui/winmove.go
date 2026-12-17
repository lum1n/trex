package ui

import (
	"encoding/json"
	"strconv"
	"strings"

	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

// beforeFor is the window a window must go before so it ends up at index
// to of order: "" means the end.
func beforeFor(order []string, id string, to int) string {
	rest := make([]string, 0, len(order))
	for _, w := range order {
		if w != id {
			rest = append(rest, w)
		}
	}
	if to < 0 {
		to = 0
	}
	if to >= len(rest) {
		return ""
	}
	return rest[to]
}

// reorder moves id just before before ("" is the end) in windows.
func reorder(windows []rexapi.Window, id, before string) []rexapi.Window {
	var moved *rexapi.Window
	out := make([]rexapi.Window, 0, len(windows))
	for i := range windows {
		if windows[i].WindowID == id {
			moved = &windows[i]
		} else {
			out = append(out, windows[i])
		}
	}
	if moved == nil {
		return windows
	}
	at := len(out)
	for i, w := range out {
		if w.WindowID == before {
			at = i
			break
		}
	}
	out = append(out, rexapi.Window{})
	copy(out[at+1:], out[at:])
	out[at] = *moved
	return out
}

func (a *App) windowOrder() []string {
	ids := make([]string, len(a.view.Windows))
	for i, w := range a.view.Windows {
		ids[i] = w.WindowID
	}
	return ids
}

// moveWindow moves a window to index to. The local view reorders at once,
// so a repeated key or a drag sees where the window went before the server
// says so; the server's next view replaces it.
func (a *App) moveWindow(id string, to int) {
	if a.view == nil {
		return
	}
	from := a.windowIndex(id)
	if from < 0 || from == to {
		return
	}
	a.moveWindowBefore(id, beforeFor(a.windowOrder(), id, to))
}

func (a *App) moveWindowBefore(id, before string) {
	a.view.Windows = reorder(a.view.Windows, id, before)
	p := a.sess("window_id", id)
	if before != "" {
		p["before_window_id"] = before
	}
	a.call("session.move_window", p, func(_ json.RawMessage, err error) {
		if err != nil {
			a.showError("session.move_window", err)
			a.fetchView()
		}
	})
	a.needDraw = true
}

// swapWindows swaps two windows' places.
func (a *App) swapWindows(i, j int) {
	ws := a.view.Windows
	if i == j || i < 0 || j < 0 || i >= len(ws) || j >= len(ws) {
		return
	}
	if i > j {
		i, j = j, i
	}
	lo, hi := ws[i].WindowID, ws[j].WindowID
	after := ""
	if j+1 < len(ws) {
		after = ws[j+1].WindowID
	}
	// [.. lo .. hi after ..] → [.. hi lo .. after ..] → [.. hi .. lo after ..]
	a.moveWindowBefore(hi, lo)
	a.moveWindowBefore(lo, after)
}

// moveWindowCommand runs :move-window and :swap-window. -L/-R, left or
// right, and -t -1/+1 move the active window one place; -t N moves it to
// index N (move-window) or swaps it with window N (swap-window).
func (a *App) moveWindowCommand(cmd, target, arg, dir string) {
	run := func(d string) {
		a.run("window.move", json.RawMessage(`{"direction":"`+d+`"}`), input.Key{})
	}
	switch {
	case dir == "left" || dir == "right":
		run(dir)
		return
	case arg == "left" || arg == "right":
		run(arg)
		return
	}
	win := a.activeWindow()
	if win == nil {
		return
	}
	t := strings.TrimPrefix(target, ":")
	if t == "" {
		t = arg
	}
	n, err := strconv.Atoi(t)
	if err != nil {
		a.showErrorText(cmd + ": give -L, -R or a window with -t, such as -t 1 or -t -1")
		return
	}
	cur := a.windowIndex(win.WindowID)
	count := len(a.view.Windows)
	to := n
	if strings.HasPrefix(t, "+") || strings.HasPrefix(t, "-") {
		to = ((cur+n)%count + count) % count
	}
	if to < 0 || to >= count {
		a.showErrorText(cmd + ": no window " + t)
		return
	}
	if cmd == "swap-window" {
		a.swapWindows(cur, to)
		return
	}
	a.moveWindow(win.WindowID, to)
}

// ---- dragging a window in the tabs strip or the rail ----

// winSlot is where the tabs strip or the rail drew a window.
type winSlot struct {
	r  layout.Rect
	id string
}

// tabDrag is a window being dragged to a new place.
type tabDrag struct {
	id   string // the window being dragged
	over string // the window under the pointer, if another one
}

func (a *App) winSlotAt(x, y int) *winSlot {
	for i := range a.winSlots {
		if a.winSlots[i].r.Contains(x, y) {
			return &a.winSlots[i]
		}
	}
	return nil
}

// dropTarget reports whether window id is where a dragged window would go.
func (a *App) dropTarget(id string) bool {
	return a.tabDrag != nil && a.tabDrag.over == id
}

// dragWindow handles the mouse while a window may be dragged. It reports
// whether it used the event.
func (a *App) dragWindow(m input.Mouse) bool {
	if a.tabDrag == nil {
		if m.Action == input.Press && m.Button == 0 && m.Wheel == 0 {
			if s := a.winSlotAt(m.X, m.Y); s != nil {
				// The click still focuses the window; holding and moving drags it.
				a.tabDrag = &tabDrag{id: s.id}
			}
		}
		return false
	}
	d := a.tabDrag
	switch m.Action {
	case input.Motion:
		over := ""
		if s := a.winSlotAt(m.X, m.Y); s != nil && s.id != d.id {
			over = s.id
		}
		if over != d.over {
			d.over = over
			a.needDraw = true
		}
	case input.Release:
		a.tabDrag = nil
		if d.over != "" && a.view != nil {
			if to := a.windowIndex(d.over); to >= 0 {
				a.moveWindow(d.id, to)
			}
		}
		a.needDraw = true
	default:
		a.tabDrag = nil
		return false
	}
	return true
}

// dropStyle marks the window a drag would drop on.
func dropStyle(st screen.Style) screen.Style {
	st.FG = stAccent.FG
	st.Attrs |= screen.Bold
	st.Underline = 1
	return st
}
