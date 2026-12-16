package ui

import (
	"encoding/json"

	"trex/internal/input"
	"trex/internal/pane"
	"trex/internal/rexapi"
)

// Synchronize-panes, as tmux's window option: while it is on for a window,
// what you type and paste goes to every tiled pane in it. The focused pane
// gets it the usual way (client.key, a paste event); the others get the
// bytes their program expects, encoded by their local mirror, through
// com.superlogical.terminal.write. The setting lives in TRex, per window.

// syncText is the badge every layout shows while the window is synchronized.
const syncText = "⇉ SYNC"

// setSync turns synchronize-panes on or off for the active window, or
// flips it for "toggle" or "".
func (a *App) setSync(state string) {
	win := a.activeWindow()
	if win == nil {
		return
	}
	if a.synced == nil {
		a.synced = map[string]bool{}
	}
	on := !a.synced[win.WindowID]
	switch state {
	case "on":
		on = true
	case "off":
		on = false
	}
	if on {
		a.synced[win.WindowID] = true
		a.showMessage("synchronize-panes on")
	} else {
		delete(a.synced, win.WindowID)
		a.showMessage("synchronize-panes off")
	}
}

// syncOn reports whether the active window is synchronized.
func (a *App) syncOn() bool {
	w := a.activeWindow()
	return w != nil && a.synced[w.WindowID]
}

// syncTargets lists the tiled blocks of win that synchronized input goes
// to besides the focused one. It is empty when the focused block isn't
// tiled (a floating pane or the popup shell), so typing there stays local.
func syncTargets(win *rexapi.Window) []string {
	var tiled []string
	focusedTiled := false
	for _, l := range win.Layers {
		if l.Kind != "tiled" {
			continue
		}
		for _, b := range l.Blocks {
			if b.BlockID == win.FocusedBlockID {
				focusedTiled = true
				continue
			}
			tiled = append(tiled, b.BlockID)
		}
	}
	if !focusedTiled {
		return nil
	}
	return tiled
}

// syncedPanes lists the other terminal panes typed input is mirrored to, if
// the active window is synchronized.
func (a *App) syncedPanes() []*pane.Pane {
	win := a.activeWindow()
	if win == nil || !a.synced[win.WindowID] {
		return nil
	}
	var out []*pane.Pane
	for _, id := range syncTargets(win) {
		if p := a.panes[id]; p != nil {
			out = append(out, p)
		}
	}
	return out
}

// syncKey types k into the synchronized window's other panes.
func (a *App) syncKey(k input.Key) {
	ev := pane.KeyEvent{Code: k.Code, Mods: uint8(k.Mods), Consumed: uint8(k.Consumed),
		Text: k.Text, Unshifted: k.Unshifted, Repeat: k.Repeat}
	for _, p := range a.syncedPanes() {
		a.writeToPane(p.Block, p.EncodeKey(ev))
		p.ScrollBottom()
	}
}

// syncPaste pastes text into the synchronized window's other panes.
func (a *App) syncPaste(text string) {
	for _, p := range a.syncedPanes() {
		a.writeToPane(p.Block, p.EncodePaste(text))
	}
}

// runSync runs `:sync [on|off]` and `:setw synchronize-panes [on|off]`;
// with no value it toggles, as tmux does.
func (a *App) runSync(val string) {
	switch val {
	case "", "toggle", "on", "off":
		var raw json.RawMessage
		if val != "" {
			raw, _ = json.Marshal(map[string]string{"state": val})
		}
		a.run("window.sync", raw, input.Key{})
	default:
		a.showErrorText("synchronize-panes: on, off or nothing to toggle, not " + val)
	}
}
