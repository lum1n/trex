package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"trex/internal/actions"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

// Layouts are different ways of placing TRex's own chrome around the
// panes. C-b L cycles through them.
//
//	classic  the tmux-like status line at the bottom
//	focus    panes label themselves in their top border; no bar; a hint
//	         panel after the prefix, toasts, and C-b a to jump to what
//	         needs you
//	tabs     a browser-like tab strip on top
//	rail     a sidebar of windows and the active window's panes
//	island   one floating pill in a corner that dodges the cursor
var layoutNames = []string{"classic", "focus", "tabs", "rail", "island"}

func validLayout(name string) bool {
	for _, n := range layoutNames {
		if n == name {
			return true
		}
	}
	return false
}

// initialLayout reads TREX_LAYOUT.
func initialLayout() string {
	if l := os.Getenv("TREX_LAYOUT"); validLayout(l) {
		return l
	}
	return "classic"
}

// setLayout switches layouts; every pane gets a new size.
func (a *App) setLayout(name string) {
	if name == "" {
		for i, n := range layoutNames {
			if n == a.lay {
				name = layoutNames[(i+1)%len(layoutNames)]
				break
			}
		}
	}
	if !validLayout(name) {
		a.showErrorText("no layout named " + name + " (try " + strings.Join(layoutNames, ", ") + ")")
		return
	}
	a.lay = name
	a.renderer.Invalidate()
	a.syncPanes()
	a.showMessage("Layout: " + name)
}

func (a *App) railWidth() int {
	return max(16, min(26, a.W/6))
}

// area is where windows go, after the layout's chrome.
func (a *App) area() layout.Rect {
	r := layout.Rect{X: 0, Y: 0, W: a.W, H: a.H}
	switch a.lay {
	case "focus", "tabs":
		r.Y, r.H = 1, a.H-1
	case "rail":
		w := a.railWidth()
		if a.W-w >= 20 {
			r.X, r.W = w, a.W-w
		}
	case "island":
	default:
		r.H = a.H - 1
	}
	if r.H < 1 {
		r.H = 1
	}
	return r
}

// target is a clickable piece of chrome.
type target struct {
	r  layout.Rect
	fn func()
}

func (a *App) click(r layout.Rect, fn func()) {
	a.targets = append(a.targets, target{r, fn})
}

// clickChrome runs the chrome target under (x, y), if any.
func (a *App) clickChrome(x, y int) bool {
	for i := len(a.targets) - 1; i >= 0; i-- {
		if a.targets[i].r.Contains(x, y) {
			a.targets[i].fn()
			return true
		}
	}
	return false
}

// drawChrome draws the layout's chrome and the pieces all modern layouts
// share. It returns a cursor when a prompt has it.
func (a *App) drawChrome(g *screen.Grid, lw *layout.Window, win *rexapi.Window) (screen.Cursor, bool) {
	a.targets = a.targets[:0]
	a.winSlots = a.winSlots[:0]
	if a.lay == "classic" {
		c, ok := a.drawStatus(g)
		for _, it := range lastStatus {
			id := it.window
			a.click(layout.Rect{X: it.x0, Y: a.H - 1, W: it.x1 - it.x0, H: 1}, func() {
				a.call("session.focus_window", a.sess("window_id", id), nil)
			})
		}
		return c, ok
	}
	switch a.lay {
	case "focus":
		a.drawPaneTitles(g, lw, win)
	case "tabs":
		a.drawTabStrip(g)
	case "rail":
		a.drawRail(g, win)
	case "island":
		a.drawIsland(g)
	}
	a.drawToasts(g)
	if a.hintVisible() {
		a.drawHints(g)
	}
	if pr, ok := a.overlay.(*prompt); ok {
		y := a.H - 1
		g.Fill(0, y, a.W, 1, screen.Cell{Width: 1})
		return pr.drawLine(g, y), true
	}
	return screen.Cursor{}, false
}

// windowCounter is "demo · 2/6": where you are, in one glance.
func (a *App) windowCounter() string {
	if a.view == nil {
		return ""
	}
	i := a.windowIndex(a.view.ActiveWindowID)
	return fmt.Sprintf("%s · %d/%d", a.sessionTitle(), i, len(a.view.Windows))
}

// paneLabel is a pane's title: number, program, directory and branch,
// and its badge.
type labelPart struct {
	text  string
	style screen.Style
	spin  bool
}

func (a *App) paneLabel(win *rexapi.Window, idx int, block string, focused bool) []labelPart {
	var parts []labelPart
	parts = append(parts, labelPart{text: fmt.Sprintf("%d", idx), style: stGrey})
	name := a.procNames[block]
	if b := win.Block(block); b != nil && b.Label != "" && b.Label != "shell" {
		name = b.Label
	}
	if name == "" {
		name = "shell"
	}
	ns := stText
	if focused {
		ns = stAccent
	}
	parts = append(parts, labelPart{text: name, style: ns})
	if code, ok := a.exitedCode(block); ok {
		// Its program is gone, so only the way on is worth the room.
		st := stGrey
		if code != 0 {
			st = stRed
		}
		return append(parts, labelPart{text: exitHint(code), style: st})
	}
	if bi := a.blocks[block]; bi != nil && bi.cwd != "" {
		parts = append(parts, labelPart{text: shortPath(bi.cwd, 28), style: stGrey})
		if a.isLocal(win, block) {
			if br := a.gitBranch(bi.cwd); br != "" {
				parts = append(parts, labelPart{text: glyphs.branch + " " + screen.Truncate(br, 20), style: styleAccent})
			}
		}
	}
	b, port := a.blockBadge(block, !focused)
	if b.rank > 0 {
		parts = append(parts, labelPart{text: b.text, style: b.style, spin: b.spin})
	}
	if port != 0 {
		parts = append(parts, labelPart{text: fmt.Sprintf(":%d", port), style: stGrey})
	}
	return parts
}

func drawParts(g *screen.Grid, x, y, maxX int, parts []labelPart) int {
	for i, p := range parts {
		if i > 0 {
			x = g.Text(x, y, maxX, " ", stText)
		}
		if p.spin {
			x = g.Text(x, y, maxX, spinFrame(), p.style)
			if p.text != "" {
				x = g.Text(x, y, maxX, " ", stText)
			}
		}
		x = g.Text(x, y, maxX, p.text, p.style)
	}
	return x
}

// ---- focus: panes label themselves ----

func (a *App) drawPaneTitles(g *screen.Grid, lw *layout.Window, win *rexapi.Window) {
	ar := lw.Area
	top := ar.Y - 1
	focused := a.focusedBlock()
	// The top border row, with junctions where vertical separators start.
	for x := ar.X; x < ar.X+ar.W; x++ {
		ch := "─"
		if lw.IsSep(x, ar.Y) && lw.IsSep(x, ar.Y+1) && !lw.IsSep(x-1, ar.Y) {
			ch = "┬"
		}
		g.Set(x, top, screen.Cell{Text: ch, Width: 1, Style: styleBorder})
	}
	// "demo · 2/6" and mode pills at the right end of the top row.
	right := a.windowCounter()
	rx := ar.X + ar.W - screen.StringWidth(right) - 2
	infoX := rx
	var pills []segment
	if a.mode != "" {
		pills = append(pills, segment{text: strings.ToUpper(a.mode), pill: pillBlue, isPill: true})
	}
	if a.copy != nil {
		pills = append(pills, segment{text: "COPY", pill: pillCyan, isPill: true})
	}
	if a.syncOn() {
		pills = append(pills, segment{text: syncText, pill: pillBlue, isPill: true})
	}
	for _, p := range pills {
		infoX -= p.width() + 1
	}
	if win == nil {
		return
	}
	for i, lp := range lw.Panes {
		if lp.Floating {
			continue
		}
		r := lp.Rect
		y := r.Y - 1
		active := lp.BlockID == focused
		if active {
			for x := r.X; x < r.X+r.W; x++ {
				if c := g.At(x, y); c != nil && c.Text == "─" {
					c.Style = styleBorderActive
				}
			}
		}
		maxX := r.X + r.W - 1
		if y == top && maxX > infoX-1 {
			maxX = infoX - 1
		}
		if maxX-r.X < 4 {
			continue
		}
		x := g.Text(r.X+1, y, maxX, " ", stText)
		x = drawParts(g, x, y, maxX, a.paneLabel(win, i, lp.BlockID, active))
		g.Text(x, y, maxX, " ", stText)
		id := lp.BlockID
		a.click(layout.Rect{X: r.X, Y: y, W: r.W, H: 1}, func() {
			a.call("session.focus_block", a.sess("block_id", id), nil)
		})
	}
	x := infoX
	for _, p := range pills {
		x = p.draw(g, x, top, a.W) + 1
	}
	if right != "" && rx > ar.X {
		x = g.Text(rx, top, a.W, " "+right+" ", stGrey)
		a.click(layout.Rect{X: rx, Y: top, W: x - rx, H: 1}, func() { a.openSwitcher(false) })
	}
}

// ---- tabs: a strip on top ----

func (a *App) drawTabStrip(g *screen.Grid) {
	if a.view == nil {
		return
	}
	y := 0
	x := pill(g, 0, y, a.W, screen.Truncate(a.sessionTitle(), 20), pillAccent)
	a.click(layout.Rect{X: 0, Y: y, W: x, H: 1}, func() { a.openSwitcher(false) })
	x++
	right := a.statusRight()
	rw := 0
	for _, s := range right {
		rw += s.width() + 1
	}
	maxX := a.W - rw - 1
	if a.message != "" {
		bg := pillBlue
		if a.msgErr {
			bg = pillRed
		}
		pill(g, x, y, maxX, screen.Truncate(a.message, max(0, maxX-x-4)), bg)
	} else {
		for i, w := range a.view.Windows {
			active := w.WindowID == a.view.ActiveWindowID
			text := fmt.Sprintf(" %d %s", i, screen.Truncate(a.windowName(w), 30))
			badges := a.windowBadges(w, active)
			width := screen.StringWidth(text) + 1
			for _, b := range badges {
				width += 1 + badgeWidth(b)
			}
			if x+width+2 > maxX {
				g.Text(x, y, maxX, "…", stGrey)
				break
			}
			x0 := x
			st, bst := stGrey, screen.Style{}
			if active {
				st = styleMutedFill
				st.Attrs |= screen.Bold
				bst = styleMutedFill
				g.Fill(x, y, width, 1, screen.Cell{Width: 1, Style: bst})
			}
			if a.dropTarget(w.WindowID) {
				st = dropStyle(st)
			}
			x = g.Text(x, y, maxX, text, st)
			for _, b := range badges {
				x = g.Text(x, y, maxX, " ", bst)
				bb := b
				if active {
					bb.style.BG = styleMutedFill.BG
				}
				x = drawBadge(g, x, y, maxX, bb)
			}
			x = g.Text(x, y, maxX, " ", bst)
			id := w.WindowID
			a.click(layout.Rect{X: x0, Y: y, W: x - x0, H: 1}, func() {
				a.call("session.focus_window", a.sess("window_id", id), nil)
			})
			a.winSlots = append(a.winSlots, winSlot{layout.Rect{X: x0, Y: y, W: x - x0, H: 1}, id})
			if i < len(a.view.Windows)-1 {
				x = g.Text(x, y, maxX, "│", styleFrame)
			}
		}
		if x+3 <= maxX {
			x0 := x + 1
			x = g.Text(x0, y, maxX, " + ", stGrey)
			a.click(layout.Rect{X: x0, Y: y, W: 3, H: 1}, func() {
				a.call("session.new_window", a.sess("layout", rexapi.ShellLayout()), nil)
			})
		}
	}
	rx := a.W - rw
	for _, s := range right {
		rx = s.draw(g, rx, y, a.W) + 1
	}
}

// ---- rail: a sidebar ----

func (a *App) drawRail(g *screen.Grid, win *rexapi.Window) {
	if a.view == nil {
		return
	}
	w := a.railWidth()
	if a.W-w < 20 {
		return
	}
	for y := 0; y < a.H; y++ {
		g.Set(w-1, y, screen.Cell{Text: "│", Width: 1, Style: styleFrame})
	}
	inner := w - 2
	y := 0
	end := pill(g, 0, y, w-1, screen.Truncate(a.sessionTitle(), inner-4), pillAccent)
	a.click(layout.Rect{X: 0, Y: y, W: end, H: 1}, func() { a.openSwitcher(false) })
	y += 2
	g.Text(1, y, w-1, "WINDOWS", stGrey)
	y++
	focused := a.focusedBlock()
	// Leave room at the bottom for context.
	bottomRows := 4
	for i, wn := range a.view.Windows {
		if y >= a.H-bottomRows {
			g.Text(1, y, w-1, "…", stGrey)
			break
		}
		active := wn.WindowID == a.view.ActiveWindowID
		name := fmt.Sprintf("%d %s", i, a.windowName(wn))
		st := stGrey
		if active {
			st = screen.Style{Attrs: screen.Bold}
			g.Text(0, y, 1, "▌", stAccent)
		}
		if a.dropTarget(wn.WindowID) {
			st = dropStyle(st)
		}
		badges := a.windowBadges(wn, active)
		bw := 0
		for _, b := range badges {
			bw += badgeWidth(b) + 1
		}
		g.Text(1, y, w-1-bw, screen.Truncate(name, inner-bw), st)
		bx := w - 1 - bw
		for _, b := range badges {
			bx = drawBadge(g, bx, y, w-1, b) + 1
		}
		id := wn.WindowID
		a.click(layout.Rect{X: 0, Y: y, W: w - 1, H: 1}, func() {
			a.call("session.focus_window", a.sess("window_id", id), nil)
		})
		a.winSlots = append(a.winSlots, winSlot{layout.Rect{X: 0, Y: y, W: w - 1, H: 1}, id})
		y++
		if !active {
			continue
		}
		// The active window's panes, as a small tree.
		var blocks []string
		for _, l := range wn.Layers {
			for _, b := range l.Blocks {
				blocks = append(blocks, b.BlockID)
			}
		}
		for j, bid := range blocks {
			if y >= a.H-bottomRows {
				break
			}
			branch := "├ "
			if j == len(blocks)-1 {
				branch = "└ "
			}
			pname := a.procNames[bid]
			if pname == "" {
				pname = "shell"
			}
			pst := stGrey
			if bid == focused {
				pst = stAccent
			}
			b, _ := a.blockBadge(bid, bid != focused)
			bw := 0
			if b.rank > 0 {
				bw = badgeWidth(b) + 1
			}
			x := g.Text(2, y, w-1, branch, styleFrame)
			g.Text(x, y, w-1-bw, screen.Truncate(pname, w-1-bw-x), pst)
			if b.rank > 0 {
				drawBadge(g, w-1-bw, y, w-1, b)
			}
			id := bid
			a.click(layout.Rect{X: 0, Y: y, W: w - 1, H: 1}, func() {
				a.call("session.focus_block", a.sess("block_id", id), nil)
			})
			y++
		}
	}
	// Context at the bottom: modes, directory, branch, time.
	y = a.H - bottomRows
	var modes []segment
	if len(a.prefix) > 0 {
		modes = append(modes, segment{text: strings.Join(a.prefixRaw, " "), pill: pillYellow, isPill: true})
	}
	if a.mode != "" {
		modes = append(modes, segment{text: strings.ToUpper(a.mode), pill: pillBlue, isPill: true})
	}
	if a.copy != nil {
		modes = append(modes, segment{text: "COPY", pill: pillCyan, isPill: true})
	}
	if a.syncOn() {
		modes = append(modes, segment{text: syncText, pill: pillBlue, isPill: true})
	}
	x := 0
	for _, m := range modes {
		x = m.draw(g, x, y, w-1) + 1
	}
	if bi := a.blocks[focused]; bi != nil && bi.cwd != "" {
		g.Text(1, y+1, w-1, shortPath(bi.cwd, inner), stText)
		if a.isLocal(win, focused) {
			if br := a.gitBranch(bi.cwd); br != "" {
				g.Text(1, y+2, w-1, screen.Truncate(glyphs.branch+" "+br, inner), stAccent)
			}
		}
	}
	g.Text(1, a.H-1, w-1, time.Now().Format("15:04"), stGrey)
	if a.message != "" {
		st := stBlue
		if a.msgErr {
			st = stRed
		}
		g.Text(7, a.H-1, w-1, screen.Truncate(a.message, w-8), st)
	}
}

// ---- island: one floating pill ----

func (a *App) drawIsland(g *screen.Grid) {
	if a.view == nil {
		return
	}
	// The most urgent thing in the session, or where you are.
	var parts []labelPart
	if len(a.prefix) > 0 {
		parts = append(parts, labelPart{text: strings.Join(a.prefixRaw, " ") + " …", style: stYellow})
	} else if a.mode != "" || a.copy != nil {
		m := strings.ToUpper(a.mode)
		if a.copy != nil {
			m = "COPY"
		}
		parts = append(parts, labelPart{text: m, style: stBlue})
	}
	if a.syncOn() {
		parts = append(parts, labelPart{text: syncText, style: stBlue})
	}
	var urgent badge
	urgentWin := ""
	for _, w := range a.view.Windows {
		for _, b := range a.windowBadges(w, w.WindowID == a.view.ActiveWindowID) {
			if b.rank > urgent.rank {
				urgent, urgentWin = b, a.windowName(w)
			}
		}
	}
	parts = append(parts, labelPart{text: a.sessionTitle(), style: stAccent})
	if w := a.activeWindow(); w != nil {
		parts = append(parts, labelPart{text: a.windowName(*w), style: stText})
	}
	if urgent.rank > 0 {
		parts = append(parts, labelPart{text: urgent.text, style: urgent.style, spin: urgent.spin})
		parts = append(parts, labelPart{text: urgentWin, style: stGrey})
	}
	if a.message != "" {
		st := stBlue
		if a.msgErr {
			st = stRed
		}
		parts = []labelPart{{text: screen.Truncate(a.message, a.W/2), style: st}}
	}
	width := 0
	for i, p := range parts {
		if i > 0 {
			width++
		}
		width += screen.StringWidth(p.text)
		if p.spin {
			width++
			if p.text != "" {
				width++
			}
		}
	}
	w := width + 4
	x := a.W - w - 1
	y := a.H - 1
	// Dodge the cursor: if it is on the island's row near it, go up top.
	if c := a.lastCursor; c.Visible && c.Y >= a.H-2 && c.X >= x-4 {
		y = 0
	}
	if x < 0 {
		return
	}
	edge := screen.Style{FG: styleMutedFill.BG}
	bg := styleMutedFill
	g.Text(x, y, a.W, glyphs.capL, edge)
	g.Fill(x+1, y, w-2, 1, screen.Cell{Width: 1, Style: bg})
	px := x + 2
	for i, p := range parts {
		if i > 0 {
			px = g.Text(px, y, a.W, " ", bg)
		}
		st := p.style
		st.BG = styleMutedFill.BG
		if p.spin {
			px = g.Text(px, y, a.W, spinFrame(), st)
			if p.text != "" {
				px = g.Text(px, y, a.W, " ", bg)
			}
		}
		px = g.Text(px, y, a.W, p.text, st)
	}
	g.Text(x+w-1, y, a.W, glyphs.capR, edge)
	a.click(layout.Rect{X: x, Y: y, W: w, H: 1}, func() { a.openSwitcher(false) })
}

// ---- toasts ----

type toast struct {
	text  string
	bg    screen.Color
	until time.Time
	block string
}

func (a *App) pushToast(text string, bg screen.Color, d time.Duration, block string) {
	if a.lay == "classic" {
		return
	}
	// One toast per pane: a newer state replaces the older.
	for i, t := range a.toasts {
		if block != "" && t.block == block {
			a.toasts = append(a.toasts[:i], a.toasts[i+1:]...)
			break
		}
	}
	a.toasts = append(a.toasts, &toast{text: text, bg: bg, until: time.Now().Add(d), block: block})
	if len(a.toasts) > 4 {
		a.toasts = a.toasts[len(a.toasts)-4:]
	}
	time.AfterFunc(d+10*time.Millisecond, a.markDirty)
	a.needDraw = true
}

func (a *App) drawToasts(g *screen.Grid) {
	now := time.Now()
	live := a.toasts[:0]
	for _, t := range a.toasts {
		if now.Before(t.until) {
			live = append(live, t)
		}
	}
	a.toasts = live
	items := append([]*toast(nil), a.toasts...)
	if a.message != "" && a.lay != "tabs" && a.lay != "rail" && a.lay != "island" {
		bg := pillBlue
		if a.msgErr {
			bg = pillRed
		}
		items = append(items, &toast{text: a.message, bg: bg})
	}
	ar := a.area()
	y := ar.Y + 1
	if a.lay == "tabs" || a.lay == "rail" {
		y = ar.Y
	}
	for i := len(items) - 1; i >= 0 && y < ar.Y+ar.H; i-- {
		t := items[i]
		text := screen.Truncate(t.text, max(10, a.W/2))
		x := a.W - pillWidth(text) - 1
		pill(g, x, y, a.W, text, t.bg)
		if t.block != "" {
			id := t.block
			a.click(layout.Rect{X: x, Y: y, W: pillWidth(text), H: 1}, func() {
				a.call("session.focus_block", a.sess("block_id", id), nil)
			})
		}
		y++
	}
}

// attention notes a pane's state changes and raises a toast when one
// newly needs the user, unless they are looking at it.
func (a *App) attention(block string) {
	b, _ := a.blockBadge(block, true)
	bi := a.info(block)
	prev := bi.lastRank
	bi.lastRank = b.rank
	if b.rank <= prev || b.rank < 2 || b.rank == 3 {
		return
	}
	if block == a.focusedBlock() {
		return
	}
	where := a.paneWhere(block)
	switch b.rank {
	case 5:
		a.pushToast("● "+where+" is waiting for you · C-b a", pillYellow, 20*time.Second, block)
	case 4:
		a.pushToast("✗ "+where+" failed", pillRed, 8*time.Second, block)
	case 2:
		a.pushToast("✓ "+where+" is done", pillGreenC, 5*time.Second, block)
	}
}

// paneWhere names a pane for a toast: its program and window.
func (a *App) paneWhere(block string) string {
	name := a.procNames[block]
	if name == "" {
		name = "a pane"
	}
	if a.view != nil {
		for i, w := range a.view.Windows {
			if w.Block(block) != nil {
				return fmt.Sprintf("%s in %d %s", name, i, a.windowName(w))
			}
		}
	}
	return name
}

// nextAttention focuses the next pane that needs the user: blocked
// first, then failed, then finished, then windows with a bell.
func (a *App) nextAttention() {
	if a.view == nil {
		return
	}
	focused := a.focusedBlock()
	type cand struct {
		block string
		rank  int
		order int
	}
	var cands []cand
	order := 0
	for _, w := range a.view.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				order++
				bd, _ := a.blockBadge(b.BlockID, true)
				r := bd.rank
				if r == 3 {
					r = 0 // working needs nothing
				}
				if r == 0 && a.bells[w.WindowID] && b.BlockID == w.FocusedBlockID {
					r = 1
				}
				if r > 0 {
					cands = append(cands, cand{b.BlockID, r, order})
				}
			}
		}
	}
	if len(cands) == 0 {
		a.showMessage("Nothing needs you")
		return
	}
	best := cands[0]
	for _, c := range cands[1:] {
		if c.rank > best.rank {
			best = c
		}
	}
	// Among equally urgent panes, go to the one after the focused pane, so
	// pressing again cycles through them.
	var same []cand
	for _, c := range cands {
		if c.rank == best.rank {
			same = append(same, c)
		}
	}
	pick := same[0]
	for i, c := range same {
		if c.block == focused {
			pick = same[(i+1)%len(same)]
		}
	}
	for i, t := range a.toasts {
		if t.block == pick.block {
			a.toasts = append(a.toasts[:i], a.toasts[i+1:]...)
			break
		}
	}
	a.call("session.focus_block", a.sess("block_id", pick.block), nil)
}

// ---- hints after the prefix ----

const hintDelay = 350 * time.Millisecond

func (a *App) hintVisible() bool {
	return len(a.prefix) > 0 && time.Since(a.prefixAt) >= hintDelay && a.overlay == nil
}

type hint struct {
	key, label string
	cat        int
}

var categoryOrder = map[string]int{"Pane": 0, "Window": 1, "Session": 2, "Client": 3}

// hints lists what the next key does after the keys typed so far.
func (a *App) hints() []hint {
	seen := map[string]bool{}
	var out []hint
	digits := false
	for _, b := range a.km.Bindings() {
		if b.Mode != "" || len(b.Keys) != len(a.prefix)+1 {
			continue
		}
		match := true
		for i, k := range a.prefix {
			if input.Canon(b.Keys[i]) != k {
				match = false
				break
			}
		}
		if !match || !a.km.Available(b.Action) {
			continue
		}
		key := input.Canon(b.Keys[len(a.prefix)])
		if seen[key] {
			continue
		}
		seen[key] = true
		if b.Action == "window.select" {
			if !digits {
				digits = true
				out = append(out, hint{"0…9", "select window", 1})
			}
			continue
		}
		label := actionLabel(b)
		cat := 4
		if act := actions.Find(b.Action); act != nil {
			if c, ok := categoryOrder[act.Category]; ok {
				cat = c
			}
		}
		// Keys that do the same, such as two resize steps, share a line.
		merged := false
		for i := range out {
			if out[i].label == label {
				out[i].key += " " + prettyKey(key)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, hint{prettyKey(key), label, cat})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].cat < out[j].cat })
	return out
}

func actionLabel(b actions.Binding) string {
	label := b.Action
	if act := actions.Find(b.Action); act != nil {
		label = act.Title
	} else if b.Action == "client.key.forward" {
		label = "(lua)"
	}
	var args map[string]any
	if len(b.Args) > 0 && json.Unmarshal(b.Args, &args) == nil {
		for _, k := range []string{"direction", "name", "index"} {
			if v, ok := args[k]; ok {
				label += " " + arrow(fmt.Sprint(v))
				break
			}
		}
	}
	return strings.ToLower(label)
}

func arrow(s string) string {
	switch s {
	case "left":
		return "←"
	case "right":
		return "→"
	case "up":
		return "↑"
	case "down":
		return "↓"
	}
	return s
}

// prettyKey shows a keymap spelling the way the key looks: shift+5 is %.
func prettyKey(k string) string {
	shifted := map[string]string{
		"shift+1": "!", "shift+2": "@", "shift+3": "#", "shift+4": "$", "shift+5": "%",
		"shift+6": "^", "shift+7": "&", "shift+8": "*", "shift+9": "(", "shift+0": ")",
		"shift+'": "\"", "shift+;": ":", "shift+[": "{", "shift+]": "}", "shift+/": "?",
		"shift+,": "<", "shift+.": ">", "shift+-": "_", "shift+=": "+", "shift+`": "~",
		"shift+\\": "|",
	}
	if s, ok := shifted[k]; ok {
		return s
	}
	if strings.HasPrefix(k, "shift+") && len(k) == 7 {
		return strings.ToUpper(k[6:])
	}
	r := strings.NewReplacer("ctrl+", "^", "alt+", "⌥", "left", "←", "right", "→", "up", "↑", "down", "↓", "pageup", "PgUp", "pagedown", "PgDn")
	return r.Replace(k)
}

func (a *App) drawHints(g *screen.Grid) {
	hs := a.hints()
	if len(hs) == 0 {
		return
	}
	colW := 28
	w := min(a.W-4, max(40, colW*4+4))
	cols := max(1, (w-4)/colW)
	rows := (len(hs) + cols - 1) / cols
	h := rows + 4
	if h > a.H-2 {
		h = a.H - 2
		rows = h - 4
	}
	r := layout.Rect{X: (a.W - w) / 2, Y: a.H - h - 1, W: w, H: h}
	if a.lay == "island" || a.lay == "rail" {
		r.Y = a.H - h
	}
	g.Fill(r.X, r.Y, r.W, r.H, screen.Cell{Width: 1})
	box(g, r, styleFrame)
	g.Text(r.X+2, r.Y, r.X+r.W-2, " "+strings.Join(a.prefixRaw, " ")+" … ", stYellow)
	// Where you are, since the layouts without a bar don't always say.
	if a.view != nil {
		x := r.X + 2
		y := r.Y + 1
		x = g.Text(x, y, r.X+r.W-2, a.sessionTitle()+"  ", stAccent)
		for i, wn := range a.view.Windows {
			st := stGrey
			if wn.WindowID == a.view.ActiveWindowID {
				st = screen.Style{Attrs: screen.Bold}
			}
			x = g.Text(x, y, r.X+r.W-2, fmt.Sprintf("%d %s", i, a.windowName(wn)), st)
			for _, b := range a.windowBadges(wn, wn.WindowID == a.view.ActiveWindowID) {
				x = g.Text(x, y, r.X+r.W-2, " ", stText)
				x = drawBadge(g, x, y, r.X+r.W-2, b)
			}
			x = g.Text(x, y, r.X+r.W-2, "   ", stText)
		}
	}
	for i, hn := range hs {
		c, row := i/rows, i%rows
		if c >= cols || row >= rows {
			break
		}
		x := r.X + 2 + c*colW
		y := r.Y + 3 + row
		kx := g.Text(x, y, x+colW, fmt.Sprintf("%-5s", hn.key), stYellow)
		g.Text(kx+1, y, x+colW-1, screen.Truncate(hn.label, max(0, x+colW-2-kx)), stGrey)
	}
}
