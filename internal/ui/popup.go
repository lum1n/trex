package ui

import (
	"encoding/json"

	"trex/internal/rexapi"
)

// The popup is a scratch shell in a floating layer, one per session, that
// C-b ` shows and hides. Hiding minimizes its layer, so the shell keeps
// running with its screen and scrollback; showing it again restores the
// layer. TRex knows it by its block ID, and after a restart by its label.

const popupLabel = "popup"

var popupBounds = []float64{0.1, 0.1, 0.8, 0.8}

type popupOp int

const (
	popupCreate popupOp = iota // there is none: make one
	popupShow                  // restore its layer and focus it
	popupHide                  // minimize its layer
	popupMove                  // it is in another window: bring it here
)

// popupStep decides what toggling the popup does. known is the popup's
// block ID if TRex made it this run. It returns the popup's block and
// layer, when there is one.
func popupStep(v *rexapi.View, known string) (op popupOp, block, layer string) {
	if v == nil {
		return popupCreate, "", ""
	}
	var win *rexapi.Window
	var lay *rexapi.Layer
	find := func(match func(b *rexapi.Block) bool) {
		for wi := range v.Windows {
			for li := range v.Windows[wi].Layers {
				l := &v.Windows[wi].Layers[li]
				if l.Kind != "floating" {
					continue
				}
				for bi := range l.Blocks {
					if match(&l.Blocks[bi]) {
						win, lay, block = &v.Windows[wi], l, l.Blocks[bi].BlockID
						return
					}
				}
			}
		}
	}
	if known != "" {
		find(func(b *rexapi.Block) bool { return b.BlockID == known })
	}
	if lay == nil {
		find(func(b *rexapi.Block) bool { return b.Label == popupLabel })
	}
	if lay == nil {
		return popupCreate, "", ""
	}
	if win.WindowID != v.ActiveWindowID {
		return popupMove, block, lay.LayerID
	}
	if lay.State != "minimized" && win.FocusedBlockID == block {
		return popupHide, block, lay.LayerID
	}
	return popupShow, block, lay.LayerID
}

// togglePopup shows the session's popup shell, or hides it if it has focus.
func (a *App) togglePopup() {
	if a.popups == nil {
		a.popups = map[string]string{}
	}
	op, block, layer := popupStep(a.view, a.popups[a.sessionID])
	switch op {
	case popupHide:
		a.call("session.set_layer_state", a.sess("layer_id", layer, "state", "minimized"), nil)
	case popupShow:
		a.call("session.set_layer_state", a.sess("layer_id", layer, "state", "normal", "focus", true), nil)
	case popupMove:
		a.floatOver(block, "popup")
	case popupCreate:
		if popupAnchor(a.activeWindow(), "") == "" {
			// Rex makes the shell outside any window; without a pane to
			// float it from, it would stay there, hidden and running.
			a.showErrorText("popup" + noAnchor)
			return
		}
		opts := map[string]any{}
		if cwd := a.popupCwd(); cwd != "" {
			opts["cwd"] = cwd
		}
		sid := a.sessionID
		a.call("session.new_block", a.sess("flavor", "com.superlogical.terminal.shell", "options", opts, "label", popupLabel), func(raw json.RawMessage, err error) {
			if err != nil {
				a.showError("popup", err)
				return
			}
			var r struct {
				BlockID string `json:"block_id"`
			}
			json.Unmarshal(raw, &r)
			if r.BlockID == "" {
				return
			}
			if sid != a.sessionID {
				// TRex switched sessions meanwhile; don't leave a detached shell.
				a.call("block.close", map[string]any{"session_id": sid, "block_id": r.BlockID}, nil)
				return
			}
			a.popups[sid] = r.BlockID
			a.floatNew(r.BlockID, "popup")
		})
	}
}

// floatOver puts a block, such as the popup, into a new floating layer of
// the active window and focuses it; what names it in errors. Rex floats
// only a block that is in a window's layout, so it goes beside a tiled pane
// first and floats from there; the calls run in order, so the split never
// reaches the screen on its own. It reports whether there was a pane to
// float from.
func (a *App) floatOver(block, what string) bool {
	anchor := popupAnchor(a.activeWindow(), block)
	if anchor == "" {
		a.showErrorText(what + noAnchor)
		return false
	}
	fail := func(_ json.RawMessage, err error) {
		if err != nil {
			a.showError(what, err)
		}
	}
	a.call("session.move_block", a.sess("block_id", block, "anchor_block_id", anchor), fail)
	a.call("session.float_block", a.sess("block_id", block, "bounds", popupBounds), fail)
	a.call("session.focus_block", a.sess("block_id", block), fail)
	return true
}

// floatNew is floatOver for a block just made, which is in no window yet.
// If it can't be placed it is closed, or it would run on out of sight.
func (a *App) floatNew(block, what string) {
	if !a.floatOver(block, what) {
		a.call("block.close", a.sess("block_id", block), nil)
	}
}

const noAnchor = ": the window has no tiled pane to open it over"

// popupAnchor is a tiled pane of w, other than block, for a floating pane
// such as the popup to float from, or "".
func popupAnchor(w *rexapi.Window, block string) string {
	anchor := ""
	if w == nil {
		return ""
	}
	for _, l := range w.Layers {
		if l.Kind == "tiled" {
			l.Layout.Leaves(func(n *rexapi.Node) {
				if anchor == "" && n.BlockID != block {
					anchor = n.BlockID
				}
			})
			break
		}
	}
	return anchor
}

// popupCwd is the focused pane's directory, if it runs on the server's own
// host so the path means the same thing to the new shell.
func (a *App) popupCwd() string {
	focused := a.focusedBlock()
	bi := a.blocks[focused]
	if bi == nil || bi.cwd == "" {
		return ""
	}
	if w := a.activeWindow(); w != nil && a.hostID != "" {
		if b := w.Block(focused); b != nil && b.HostID != "" && b.HostID != a.hostID {
			return ""
		}
	}
	return bi.cwd
}
