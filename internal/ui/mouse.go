package ui

import (
	"encoding/json"

	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/pane"
)

type drag struct {
	border layout.Border
	last   float64
}

func (a *App) handleMouse(m input.Mouse) {
	lw := a.lastLay
	if lw == nil || a.overlay != nil && a.overlay.fullscreen() {
		return
	}
	// A window dragged to a new place in the tabs strip or the rail.
	if a.drag == nil && a.dragWindow(m) {
		return
	}
	// The layout's chrome: tabs, rail, titles, toasts, the island.
	if m.Action == input.Press && m.Button == 0 && m.Wheel == 0 && a.drag == nil {
		if a.clickChrome(m.X, m.Y) {
			return
		}
	}
	if !a.area().Contains(m.X, m.Y) && a.drag == nil {
		return
	}
	// Dragging a border.
	if a.drag != nil {
		switch m.Action {
		case input.Motion:
			b := a.drag.border
			pos := m.X
			if !b.Vertical {
				pos = m.Y
			}
			ratio := float64(pos-b.Start) / float64(b.Size)
			if ratio < 0.05 {
				ratio = 0.05
			}
			if ratio > 0.95 {
				ratio = 0.95
			}
			if ratio != a.drag.last {
				a.drag.last = ratio
				dir := "horizontal"
				if !b.Vertical {
					dir = "vertical"
				}
				a.call("session.resize_pane", a.sess("direction", dir, "before_block_id", b.Before, "after_block_id", b.After, "ratio", ratio), func(_ json.RawMessage, _ error) {})
			}
		case input.Release:
			a.drag = nil
		}
		return
	}
	if m.Action == input.Press && m.Button == 0 && m.Wheel == 0 {
		if b := lw.BorderAt(m.X, m.Y); b != nil {
			a.drag = &drag{border: *b}
			return
		}
	}
	lp := lw.PaneAt(m.X, m.Y)
	if lp == nil {
		return
	}
	p := a.panes[lp.BlockID]
	if p == nil {
		return
	}
	focused := a.focusedBlock()
	px, py := m.X-lp.Rect.X, m.Y-lp.Rect.Y
	inside := lp.Rect.Contains(m.X, m.Y)

	if m.Action == input.Press && m.Wheel == 0 && lp.BlockID != focused {
		a.call("session.focus_block", a.sess("block_id", lp.BlockID), nil)
		if a.copy != nil {
			a.exitCopy()
		}
	}
	if !inside {
		return
	}
	tracking := p.MouseTracking() && a.copy == nil
	if m.Wheel != 0 {
		if tracking {
			btn := 4
			if m.Wheel > 0 {
				btn = 5
			}
			a.writeToPane(lp.BlockID, p.EncodeMouse(pane.MouseEvent{X: px, Y: py, Button: btn, Shift: m.Mods&input.Shift != 0, Alt: m.Mods&input.Alt != 0, Ctrl: m.Mods&input.Ctrl != 0}))
			return
		}
		if p.AltScreen() {
			// A full-screen program without mouse support: arrows, as
			// terminals do in alternate scroll mode.
			code, name := "arrow_up", "up"
			if m.Wheel > 0 {
				code, name = "arrow_down", "down"
			}
			for i := 0; i < 3; i++ {
				a.sendKeyTo(lp.BlockID, input.NamedKey(code, name, 0))
			}
			return
		}
		// Scroll history in copy mode, as tmux does.
		if m.Wheel < 0 && a.copy == nil && lp.BlockID == a.focusedBlock() {
			a.enterCopy()
			if a.copy != nil {
				a.copy.exitAtEnd = true
			}
		}
		if a.copy != nil && a.copy.block == lp.BlockID {
			p.Scroll(3 * m.Wheel)
			a.copy.updateSelection(a)
			if total, off, length := p.Scrollbar(); m.Wheel > 0 && a.copy.exitAtEnd && !a.copy.selecting && off+length >= total {
				a.exitCopy()
			}
		}
		return
	}
	if tracking {
		ev := pane.MouseEvent{X: px, Y: py, Button: m.Button, Shift: m.Mods&input.Shift != 0, Alt: m.Mods&input.Alt != 0, Ctrl: m.Mods&input.Ctrl != 0}
		switch m.Action {
		case input.Press:
			a.mouseBtn = true
		case input.Release:
			ev.Action = 1
			a.mouseBtn = false
		case input.Motion:
			ev.Action = 2
			ev.Pressed = a.mouseBtn
		}
		a.writeToPane(lp.BlockID, p.EncodeMouse(ev))
		return
	}
	// No mouse program: drag to select and copy, as tmux does.
	switch m.Action {
	case input.Press:
		if m.Button == 0 && lp.BlockID == a.focusedBlock() {
			if a.copy != nil && a.copy.block == lp.BlockID {
				a.copy.selecting = false
				p.ClearSelection()
			}
		}
	case input.Motion:
		if m.Button != 0 || lp.BlockID != a.focusedBlock() {
			return
		}
		if a.copy == nil {
			a.enterCopy()
			if a.copy == nil {
				return
			}
			a.copy.exitAtEnd = true
		}
		c := a.copy
		if !c.selecting {
			c.cx, c.cy = px, py
			c.clamp(a)
			c.startSelection(a, false)
			c.rect = m.Mods&input.Alt != 0
		}
		c.moveTo(a, px, py)
	case input.Release:
		if a.copy != nil && a.copy.selecting && a.copy.block == lp.BlockID {
			if t := a.copy.selectionText(a); t != "" {
				a.setClipboard(t)
			}
			a.exitCopy()
		}
	}
}

// writeToPane types bytes into a pane, in order with keys.
func (a *App) writeToPane(block string, b []byte) {
	if len(b) == 0 {
		return
	}
	a.call("client.action", a.sess("action", "com.superlogical.terminal.write", "block_id", block, "args", map[string]any{"data": string(b)}), nil)
}

func (a *App) sendKeyTo(block string, k input.Key) {
	a.call("client.key", a.sess("block_id", block, "key", k.Payload()), nil)
}
