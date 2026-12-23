package ui

import (
	"fmt"
	"strings"
	"unicode"

	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/pane"
	"trex/internal/screen"
)

// copyMode is tmux's copy mode with vi keys, on the focused pane's
// local mirror: scrollback, a cursor, a selection, and search.
type copyMode struct {
	block     string
	cx, cy    int // cursor, viewport cells
	selecting bool
	line      bool
	rect      bool
	ax, ay    int // anchor, screen cells (history included)
	search    string
	back      bool
	exitAtEnd bool // entered with the wheel: leave on reaching the bottom
}

func (a *App) enterCopy() {
	b := a.focusedBlock()
	p := a.panes[b]
	if p == nil {
		return
	}
	if a.copy != nil && a.copy.block == b {
		return
	}
	cols, rows := p.Size()
	_ = cols
	c := &copyMode{block: b, cy: rows - 1}
	// Start at the program's cursor, as tmux does.
	if a.lastLay != nil {
		if lp := a.lastLay.Find(b); lp != nil {
			cur := p.Draw(screen.NewGrid(lp.Rect.W, lp.Rect.H), 0, 0, lp.Rect.W, lp.Rect.H)
			if cur.Visible {
				c.cx, c.cy = cur.X, cur.Y
			}
		}
	}
	a.copy = c
}

func (a *App) exitCopy() {
	if a.copy == nil {
		return
	}
	if p := a.panes[a.copy.block]; p != nil {
		p.ClearSelection()
		p.ScrollBottom()
	}
	a.copy = nil
}

func (c *copyMode) pane(a *App) *pane.Pane { return a.panes[c.block] }

// move puts the cursor at viewport row y, scrolling when it leaves the view.
func (c *copyMode) moveTo(a *App, x, y int) {
	p := c.pane(a)
	_, rows := p.Size()
	if y < 0 {
		p.Scroll(y)
		y = 0
	} else if y >= rows {
		p.Scroll(y - rows + 1)
		y = rows - 1
	}
	c.cx, c.cy = x, y
	c.clamp(a)
	c.updateSelection(a)
}

func (c *copyMode) clamp(a *App) {
	cols, rows := c.pane(a).Size()
	c.cx = max(0, min(c.cx, cols-1))
	c.cy = max(0, min(c.cy, rows-1))
}

func (c *copyMode) page(a *App, dir int) {
	_, rows := c.pane(a).Size()
	c.pane(a).Scroll(dir * max(1, rows-1))
	c.updateSelection(a)
}

func (c *copyMode) curScreen(a *App) (int, int) {
	y, _ := c.pane(a).ScreenRow(c.cy)
	return c.cx, y
}

func (c *copyMode) updateSelection(a *App) {
	if !c.selecting {
		return
	}
	c.selectionText(a)
}

func (c *copyMode) selectionText(a *App) string {
	p := c.pane(a)
	x, y := c.curScreen(a)
	ax, ay := c.ax, c.ay
	if c.line {
		cols, _ := p.Size()
		if ay > y || ay == y && ax > x {
			ax, x = cols-1, 0
		} else {
			ax, x = 0, cols-1
		}
	}
	return p.Select(ax, ay, x, y, c.rect)
}

func (c *copyMode) startSelection(a *App, line bool) {
	c.selecting = true
	c.line = line
	c.ax, c.ay = c.curScreen(a)
	c.updateSelection(a)
}

func (c *copyMode) wordMove(a *App, forward, end bool) {
	p := c.pane(a)
	row := p.RowText(c.cy)
	isWord := func(i int) bool {
		return i >= 0 && i < len(row) && (unicode.IsLetter(row[i]) || unicode.IsDigit(row[i]) || row[i] == '_')
	}
	x := c.cx
	if forward {
		if end {
			x++
			for x < len(row) && !isWord(x) {
				x++
			}
			for x+1 < len(row) && isWord(x+1) {
				x++
			}
		} else {
			for x < len(row) && isWord(x) {
				x++
			}
			for x < len(row) && !isWord(x) {
				x++
			}
		}
		if x >= len(row) {
			c.moveTo(a, 0, c.cy+1)
			return
		}
	} else {
		x--
		for x > 0 && !isWord(x) {
			x--
		}
		for x > 0 && isWord(x-1) {
			x--
		}
		if x < 0 {
			c.moveTo(a, 0, c.cy-1)
			return
		}
	}
	c.moveTo(a, x, c.cy)
}

// runeCol is the column where rune i of line starts, counting wide
// characters as two; at the line's length it is the column after the last.
func runeCol(line []rune, i int) int {
	return screen.StringWidth(string(line[:i]))
}

// runeAtCol is the index of the first rune of line that starts at column
// col or after it.
func runeAtCol(line []rune, col int) int {
	x := 0
	for i, r := range line {
		if x >= col {
			return i
		}
		x += screen.RuneWidth(r)
	}
	return len(line)
}

func (c *copyMode) find(a *App, back bool) {
	if c.search == "" {
		return
	}
	p := c.pane(a)
	lines := p.Lines()
	_, y := c.curScreen(a)
	x := c.cx
	if back {
		for row := y; row >= 0; row-- {
			if row >= len(lines) {
				continue
			}
			l := []rune(lines[row])
			end := len(l)
			if row == y {
				end = runeAtCol(l, x)
			}
			if i := strings.LastIndex(string(l[:end]), c.search); i >= 0 {
				c.jump(a, runeCol(l, len([]rune(string(l[:end])[:i]))), row)
				return
			}
		}
	} else {
		for row := y; row < len(lines); row++ {
			l := []rune(lines[row])
			start := 0
			if row == y {
				start = runeAtCol(l, x+1)
			}
			if i := strings.Index(string(l[start:]), c.search); i >= 0 {
				c.jump(a, runeCol(l, start+len([]rune(string(l[start:])[:i]))), row)
				return
			}
		}
	}
	a.showErrorText("Search failed: " + c.search)
}

func (c *copyMode) jump(a *App, x, screenRow int) {
	vy := c.pane(a).ScrollToRow(screenRow)
	c.cx, c.cy = x, vy
	c.clamp(a)
	c.updateSelection(a)
}

func (c *copyMode) copyAndExit(a *App) {
	if c.selecting {
		if t := c.selectionText(a); t != "" {
			a.setClipboard(t)
		}
	}
	a.exitCopy()
}

func (c *copyMode) key(a *App, k input.Key) bool {
	p := c.pane(a)
	if p == nil {
		a.exitCopy()
		return true
	}
	_, rows := p.Size()
	ctrl := k.Mods&input.Ctrl != 0
	t := k.Text
	if ctrl {
		switch k.Unshifted {
		case 'u':
			c.moveTo(a, c.cx, c.cy-rows/2)
		case 'd':
			c.moveTo(a, c.cx, c.cy+rows/2)
		case 'b':
			c.page(a, -1)
		case 'f':
			c.page(a, 1)
		case 'y':
			c.moveTo(a, c.cx, c.cy-1)
		case 'e':
			c.moveTo(a, c.cx, c.cy+1)
		case 'v':
			c.rect = !c.rect
			if !c.selecting {
				c.startSelection(a, false)
			}
			c.updateSelection(a)
		case 'c':
			a.exitCopy()
		case 'j':
			c.copyAndExit(a)
		default:
			return false
		}
		return true
	}
	switch {
	case k.Name == "esc":
		if c.selecting {
			c.selecting = false
			p.ClearSelection()
		} else {
			a.exitCopy()
		}
	case t == "q":
		a.exitCopy()
	case k.Name == "enter" || t == "y":
		c.copyAndExit(a)
	case k.Name == "left" || t == "h":
		c.moveTo(a, c.cx-1, c.cy)
	case k.Name == "right" || t == "l":
		c.moveTo(a, c.cx+1, c.cy)
	case k.Name == "up" || t == "k":
		c.moveTo(a, c.cx, c.cy-1)
	case k.Name == "down" || t == "j":
		c.moveTo(a, c.cx, c.cy+1)
	case k.Name == "pageup":
		c.page(a, -1)
	case k.Name == "pagedown":
		c.page(a, 1)
	case k.Name == "home" || t == "0" || t == "^":
		c.moveTo(a, 0, c.cy)
	case k.Name == "end" || t == "$":
		row := p.RowText(c.cy)
		x := len(row) - 1
		for x > 0 && (row[x] == ' ' || row[x] == 0) {
			x--
		}
		c.moveTo(a, x, c.cy)
	case t == "g":
		p.ScrollTop()
		c.moveTo(a, 0, 0)
	case t == "G":
		p.ScrollBottom()
		c.moveTo(a, 0, rows-1)
	case t == "H":
		c.moveTo(a, c.cx, 0)
	case t == "M":
		c.moveTo(a, c.cx, rows/2)
	case t == "L":
		c.moveTo(a, c.cx, rows-1)
	case t == "w":
		c.wordMove(a, true, false)
	case t == "e":
		c.wordMove(a, true, true)
	case t == "b":
		c.wordMove(a, false, false)
	case t == " " || t == "v":
		c.startSelection(a, false)
	case t == "V":
		c.startSelection(a, true)
	case t == "/" || t == "?":
		back := t == "?"
		label := "(search down) "
		if back {
			label = "(search up) "
		}
		a.openPrompt(label, "", func(s string) {
			if a.copy == c {
				c.search, c.back = s, back
				c.find(a, back)
			}
		})
	case t == "n":
		c.find(a, c.back)
	case t == "N":
		c.find(a, !c.back)
	default:
		return false
	}
	return true
}

func (c *copyMode) draw(a *App, g *screen.Grid, r layout.Rect) screen.Cursor {
	p := c.pane(a)
	if p == nil {
		return screen.Cursor{}
	}
	total, offset, length := p.Scrollbar()
	pos := fmt.Sprintf("[%d/%d]", max(0, total-length-offset), max(0, total-length))
	if c.selecting {
		pos = "[sel] " + pos
	}
	x := r.X + r.W - screen.StringWidth(pos)
	if x < r.X {
		x = r.X
	}
	g.Text(x, r.Y, r.X+r.W, pos, styleCopyPos)
	return screen.Cursor{Visible: c.cx < r.W && c.cy < r.H, X: r.X + c.cx, Y: r.Y + c.cy, Shape: 2}
}
