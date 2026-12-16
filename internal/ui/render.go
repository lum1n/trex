package ui

import (
	"fmt"

	"trex/internal/layout"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

func (a *App) render() {
	if a.W <= 0 || a.H <= 0 {
		return
	}
	g, cur := a.frame()
	a.out.Write(a.renderer.Frame(g, cur))
}

// frame draws the screen.
func (a *App) frame() (*screen.Grid, screen.Cursor) {
	g := screen.NewGrid(a.W, a.H)
	cur := screen.Cursor{}
	area := a.area()
	win := a.activeWindow()
	lw := layout.Build(win, area)
	a.lastLay = lw
	focused := a.focusedBlock()

	if a.overlay != nil && a.overlay.fullscreen() {
		a.overlay.draw(a, g, area)
	} else {
		var fr *layout.Pane
		for i := range lw.Panes {
			p := &lw.Panes[i]
			if p.Floating {
				a.drawFrame(g, p, win, p.BlockID == focused)
			}
			c := a.drawPane(g, p)
			if p.BlockID == focused {
				cur = c
				fr = p
			}
		}
		a.drawSeparators(g, lw, focused)
		if a.copy != nil && fr != nil {
			cur = a.copy.draw(a, g, fr.Rect)
		}
		if dp, ok := a.overlay.(*displayPanes); ok {
			dp.drawOver(a, g, lw)
		}
		if hm, ok := a.overlay.(*hintMode); ok {
			hm.drawOver(a, g, lw)
		}
		if sw, ok := a.overlay.(*switcher); ok {
			sw.draw(a, g, area)
			cur = screen.Cursor{Visible: true, X: sw.cursorX, Y: sw.cursorY, Shape: 6}
		}
		if pl, ok := a.overlay.(*palette); ok {
			pl.draw(a, g, area)
			cur = screen.Cursor{Visible: true, X: pl.cursorX, Y: pl.cursorY, Shape: 6}
		}
	}
	if win == nil {
		msg := "No windows. Press " + "ctrl+b c" + " to make one."
		g.Text((a.W-screen.StringWidth(msg))/2, area.H/2, a.W, msg, styleDim)
	}
	a.lastCursor = cur
	if c, ok := a.drawChrome(g, lw, win); ok {
		cur = c
	}
	if a.overlay != nil && a.overlay.fullscreen() {
		cur.Visible = false
	}
	a.drawReconnecting(g)
	return g, cur
}

func (a *App) drawPane(g *screen.Grid, lp *layout.Pane) screen.Cursor {
	p := a.panes[lp.BlockID]
	r := lp.Rect
	if p == nil {
		return screen.Cursor{}
	}
	ready, exited, err := p.Status()
	if !ready {
		msg := "connecting…"
		if err != nil {
			msg = err.Error()
		}
		g.Text(r.X+max(0, (r.W-screen.StringWidth(msg))/2), r.Y+r.H/2, r.X+r.W, screen.Truncate(msg, r.W), styleDim)
		return screen.Cursor{}
	}
	c := p.Draw(g, r.X, r.Y, r.W, r.H)
	if a.dimPane(lp.BlockID, a.focusedBlock()) {
		dimRect(g, r)
	}
	// The focus layout says it in the pane's top border; elsewhere, and
	// for floating panes, it goes over the pane's bottom line.
	if exited != nil && (a.lay != "focus" || lp.Floating) {
		msg := " " + exitHint(*exited) + " "
		g.Text(r.X, r.Y+r.H-1, r.X+r.W, screen.Truncate(msg, r.W), styleMessage)
	}
	return c
}

func (a *App) drawFrame(g *screen.Grid, p *layout.Pane, win *rexapi.Window, active bool) {
	f := p.Frame
	st := styleBorder
	if active {
		st = styleBorderActive
	}
	g.Fill(f.X, f.Y, f.W, f.H, screen.Cell{Width: 1})
	for x := f.X + 1; x < f.X+f.W-1; x++ {
		g.Set(x, f.Y, screen.Cell{Text: "─", Width: 1, Style: st})
		g.Set(x, f.Y+f.H-1, screen.Cell{Text: "─", Width: 1, Style: st})
	}
	for y := f.Y + 1; y < f.Y+f.H-1; y++ {
		g.Set(f.X, y, screen.Cell{Text: "│", Width: 1, Style: st})
		g.Set(f.X+f.W-1, y, screen.Cell{Text: "│", Width: 1, Style: st})
	}
	g.Set(f.X, f.Y, screen.Cell{Text: "╭", Width: 1, Style: st})
	g.Set(f.X+f.W-1, f.Y, screen.Cell{Text: "╮", Width: 1, Style: st})
	g.Set(f.X, f.Y+f.H-1, screen.Cell{Text: "╰", Width: 1, Style: st})
	g.Set(f.X+f.W-1, f.Y+f.H-1, screen.Cell{Text: "╯", Width: 1, Style: st})
	title := a.paneTitle(win, p.BlockID)
	if title != "" && f.W > 6 {
		g.Text(f.X+2, f.Y, f.X+f.W-2, " "+screen.Truncate(title, f.W-6)+" ", st)
	}
}

func (a *App) paneTitle(win *rexapi.Window, block string) string {
	if win != nil {
		if b := win.Block(block); b != nil && b.Label != "" {
			return b.Label
		}
	}
	if p := a.panes[block]; p != nil {
		return p.Title()
	}
	return ""
}

// box characters by which neighbors are lines: up, down, left, right.
var boxChars = [16]string{
	0b0000: "·", 0b1000: "│", 0b0100: "│", 0b1100: "│",
	0b0010: "─", 0b0001: "─", 0b0011: "─",
	0b1010: "┘", 0b1001: "└", 0b0110: "┐", 0b0101: "┌",
	0b1110: "┤", 0b1101: "├", 0b1011: "┴", 0b0111: "┬", 0b1111: "┼",
}

func (a *App) drawSeparators(g *screen.Grid, lw *layout.Window, focused string) {
	ar := lw.Area
	var fr layout.Rect
	hasFocus := false
	if fp := lw.Find(focused); fp != nil && !fp.Floating {
		fr = fp.Rect
		hasFocus = true
	}
	for y := ar.Y; y < ar.Y+ar.H; y++ {
		for x := ar.X; x < ar.X+ar.W; x++ {
			if !lw.IsSep(x, y) {
				continue
			}
			if c := g.At(x, y); c != nil && c.Text != "" && c.Text != " " && !isBox(c.Text) {
				continue // a floating layer is drawn here
			}
			n := 0
			if lw.IsSep(x, y-1) {
				n |= 0b1000
			}
			if lw.IsSep(x, y+1) {
				n |= 0b0100
			}
			if lw.IsSep(x-1, y) {
				n |= 0b0010
			}
			if lw.IsSep(x+1, y) {
				n |= 0b0001
			}
			st := styleBorder
			if hasFocus && x >= fr.X-1 && x <= fr.X+fr.W && y >= fr.Y-1 && y <= fr.Y+fr.H {
				st = styleBorderActive
			}
			g.Set(x, y, screen.Cell{Text: boxChars[n], Width: 1, Style: st})
		}
	}
}

func isBox(s string) bool {
	for _, b := range boxChars {
		if b == s {
			return true
		}
	}
	return false
}

// drawReconnecting puts a pill at the top middle of the screen, over
// whatever the layout drew there, while the connection is being retried.
func (a *App) drawReconnecting(g *screen.Grid) {
	if a.reconnecting == 0 || a.W < 5 {
		return
	}
	text := screen.Truncate(reconnectingText(a.reconnecting), a.W-4)
	pill(g, max(0, (a.W-pillWidth(text))/2), 0, a.W, text, pillRed)
}

func reconnectingText(attempt int) string {
	return fmt.Sprintf("reconnecting… (attempt %d)", attempt)
}
