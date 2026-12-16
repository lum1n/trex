package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"trex/internal/actions"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/screen"
)

// palette is the command palette: a fuzzy list over TRex's actions and the
// server's, in a floating panel like the switcher's.
type palette struct {
	query  []rune
	items  []palItem
	rows   []palRow // filtered, in order
	sel    int
	opened time.Time

	cursorX, cursorY int // the query's text cursor, after a draw
}

type palItem struct {
	name, title, category string
	key                   string // the bound key, pretty; "" if none
	command               string // the prompt's command, for actions that need args
	needsArgs             bool
}

type palRow struct {
	it      *palItem
	matches []int // rune indexes of the title that matched
	score   int
}

// openPalette shows the command palette.
func (a *App) openPalette() {
	p := &palette{opened: time.Now(), items: paletteItems(a.km)}
	for d := 16 * time.Millisecond; d <= openAnim+16*time.Millisecond; d += 16 * time.Millisecond {
		time.AfterFunc(d, a.markDirty)
	}
	p.filter()
	a.overlay = p
}

// paletteItems lists TRex's actions, then the server's that TRex doesn't
// have, grouped by category, each with the key that runs it.
func paletteItems(km *actions.Keymap) []palItem {
	var items []palItem
	for i := range actions.All {
		act := &actions.All[i]
		if act.Name == "client.palette" {
			continue
		}
		cmd := act.Command
		if cmd == "" {
			cmd = act.Name
		}
		items = append(items, palItem{name: act.Name, title: act.Title, category: act.Category,
			key: bindingKey(km.KeyFor(act.Name)), command: cmd, needsArgs: act.NeedsArgs()})
	}
	for _, sa := range km.ServerActions() {
		if actions.Find(sa.Name) != nil {
			continue
		}
		title := sa.Title
		if title == "" {
			title = sa.Name
		}
		cat := "Rex"
		if sa.Kind != "" {
			cat = strings.ToUpper(sa.Kind[:1]) + sa.Kind[1:]
		}
		items = append(items, palItem{name: sa.Name, title: title, category: cat,
			key: bindingKey(km.KeyFor(sa.Name)), command: sa.Name})
	}
	sort.SliceStable(items, func(i, j int) bool { return catRank(items[i].category) < catRank(items[j].category) })
	return items
}

func catRank(c string) int {
	if r, ok := categoryOrder[c]; ok {
		return r
	}
	return len(categoryOrder)
}

// bindingKey shows a binding's keys the way they look, as the hint panel
// does: ctrl+b shift+5 is ^b %.
func bindingKey(b *actions.Binding) string {
	if b == nil {
		return ""
	}
	keys := make([]string, len(b.Keys))
	for i, k := range b.Keys {
		keys[i] = prettyKey(input.Canon(k))
	}
	s := strings.Join(keys, " ")
	if b.Mode != "" {
		s = b.Mode + ": " + s
	}
	return s
}

// filter matches the query against each title, falling back to the
// action's name and command so "pane.split" and "split-window" find it too.
func (p *palette) filter() {
	p.rows = p.rows[:0]
	for i := range p.items {
		it := &p.items[i]
		m, score, ok := fuzzy(p.query, it.title)
		if !ok {
			_, s1, ok1 := fuzzy(p.query, it.name)
			_, s2, ok2 := fuzzy(p.query, it.command)
			if !ok1 && !ok2 {
				continue
			}
			// Below a title match of the same strength.
			m, score = nil, max(s1, s2)-1
		}
		p.rows = append(p.rows, palRow{it: it, matches: m, score: score})
	}
	if len(p.query) > 0 {
		sort.SliceStable(p.rows, func(i, j int) bool { return p.rows[i].score > p.rows[j].score })
		p.sel = 0
	}
	if p.sel >= len(p.rows) {
		p.sel = max(0, len(p.rows)-1)
	}
}

func (p *palette) fullscreen() bool { return false }

// pageStep is how far page keys move in a floating list.
func pageStep(a *App) int { return max(1, a.area().H/3) }

func (p *palette) key(a *App, k input.Key) bool {
	ctrl := k.Mods&input.Ctrl != 0
	switch {
	case k.Name == "esc" || ctrl && (k.Unshifted == 'c' || k.Unshifted == 'g'):
		a.overlay = nil
	case k.Name == "enter":
		p.choose(a)
	case k.Name == "up" || ctrl && (k.Unshifted == 'p' || k.Unshifted == 'k'):
		if p.sel > 0 {
			p.sel--
		}
	case k.Name == "down" || ctrl && (k.Unshifted == 'n' || k.Unshifted == 'j'):
		if p.sel < len(p.rows)-1 {
			p.sel++
		}
	case k.Name == "pageup" || ctrl && k.Unshifted == 'b':
		p.sel = max(0, p.sel-pageStep(a))
	case k.Name == "pagedown" || ctrl && k.Unshifted == 'f':
		p.sel = max(0, min(len(p.rows)-1, p.sel+pageStep(a)))
	case k.Name == "home":
		p.sel = 0
	case k.Name == "end":
		p.sel = max(0, len(p.rows)-1)
	case k.Name == "backspace":
		if len(p.query) > 0 {
			p.query = p.query[:len(p.query)-1]
			p.filter()
		}
	case ctrl && (k.Unshifted == 'u' || k.Unshifted == 'w'):
		p.query = nil
		p.filter()
	case k.Text != "" && k.Mods&(input.Ctrl|input.Alt|input.Super) == 0:
		p.query = append(p.query, []rune(k.Text)...)
		p.filter()
	}
	a.needDraw = true
	return true
}

// choose runs the selected action. One that can't run without arguments
// opens the command prompt with its command typed, for the rest.
func (p *palette) choose(a *App) {
	if p.sel >= len(p.rows) {
		return
	}
	it := p.rows[p.sel].it
	a.overlay = nil
	if it.needsArgs {
		a.openPrompt(":", it.command+" ", a.runCommand)
		return
	}
	a.run(it.name, nil, input.Key{})
}

func (p *palette) panelRect(area layout.Rect) layout.Rect {
	w := min(area.W-4, max(50, area.W*3/5), 90)
	h := min(area.H-2, max(12, area.H*3/5))
	if w < 30 || h < 6 {
		w, h = area.W, area.H
	}
	if t := time.Since(p.opened); t < openAnim {
		f := 0.85 + 0.15*float64(t)/float64(openAnim)
		w, h = int(float64(w)*f), int(float64(h)*f)
	}
	return layout.Rect{X: area.X + (area.W-w)/2, Y: area.Y + (area.H-h)/2, W: w, H: h}
}

func (p *palette) draw(a *App, g *screen.Grid, area layout.Rect) {
	// Dim the session behind the panel.
	for y := area.Y; y < area.Y+area.H; y++ {
		for x := area.X; x < area.X+area.W; x++ {
			if c := g.At(x, y); c != nil {
				c.Style.Attrs |= screen.Faint
				c.Style.Attrs &^= screen.Bold
			}
		}
	}
	r := p.panelRect(area)
	g.Fill(r.X, r.Y, r.W, r.H, screen.Cell{Width: 1})
	box(g, r, styleFrame)
	g.Text(r.X+2, r.Y, r.X+r.W-2, " Actions ", styleAccentB)
	count := fmt.Sprintf(" %d/%d ", len(p.rows), len(p.items))
	g.Text(r.X+r.W-2-screen.StringWidth(count), r.Y, r.X+r.W-1, count, styleHint)

	in := layout.Rect{X: r.X + 2, Y: r.Y + 1, W: r.W - 4, H: r.H - 2}
	x := g.Text(in.X, in.Y, in.X+in.W, "❯ ", styleAccentB)
	if len(p.query) == 0 {
		g.Text(x, in.Y, in.X+in.W, "type to filter", styleHint)
	} else {
		x = g.Text(x, in.Y, in.X+in.W, string(p.query), screen.Style{Attrs: screen.Bold})
	}
	p.cursorX, p.cursorY = x, in.Y
	g.Text(in.X, in.Y+1, in.X+in.W, strings.Repeat("─", in.W), styleFrame)

	p.drawList(g, layout.Rect{X: in.X, Y: in.Y + 2, W: in.W, H: in.H - 3})
	hint := "↑↓ select  ↵ run  esc close"
	if p.sel < len(p.rows) && p.rows[p.sel].it.needsArgs {
		hint = "↑↓ select  ↵ type its arguments  esc close"
	}
	g.Text(in.X, in.Y+in.H-1, in.X+in.W, hint, styleHint)
}

func (p *palette) drawList(g *screen.Grid, r layout.Rect) {
	if len(p.rows) == 0 {
		g.Text(r.X+2, r.Y, r.X+r.W, "no actions match", styleHint)
		return
	}
	catW := 0
	for _, it := range p.items {
		catW = max(catW, screen.StringWidth(it.category))
	}
	top := 0
	if p.sel >= r.H {
		top = p.sel - r.H + 1
	}
	for i := 0; i < r.H && top+i < len(p.rows); i++ {
		row := p.rows[top+i]
		it := row.it
		y := r.Y + i
		selected := top+i == p.sel
		base := screen.Style{}
		if selected {
			g.Text(r.X, y, r.X+1, "▌", styleAccentB)
			base = styleRowSel
		}
		// The key on the right, the category after the title.
		maxX := r.X + r.W
		if it.key != "" {
			kx := r.X + r.W - screen.StringWidth(it.key)
			g.Text(kx, y, r.X+r.W, it.key, styleAccent)
			maxX = kx - 2
		}
		x := r.X + 2
		if catW > 0 && maxX-x > catW+12 {
			g.Text(x, y, maxX, it.category, styleHint)
			x += catW + 2
		}
		matched := map[int]bool{}
		for _, m := range row.matches {
			matched[m] = true
		}
		for ci, ch := range []rune(it.title) {
			st := base
			if matched[ci] {
				st = styleAccentB
			}
			nx := g.Text(x, y, maxX, string(ch), st)
			if nx == x {
				break
			}
			x = nx
		}
		if it.needsArgs {
			g.Text(x, y, maxX, "…", styleHint)
		}
	}
}
