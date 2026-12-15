package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/pane"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

// switcher is TRex's session and window switcher: a floating panel over
// the dimmed session, with a fuzzy filter, a session list, and a live
// miniature of the selected session's window.
type switcher struct {
	query    []rune
	sessions []*swSession
	rows     []swRow // filtered, in order
	sel      int
	opened   time.Time
	loaded   bool
	previews map[string]*pane.Pane // block -> mirror, for other sessions
	attached map[string]bool       // sessions attached for previews
	dirs     []swDir               // the sessionizer's directories

	cursorX, cursorY int // the query's text cursor, after a draw
}

type swSession struct {
	info    rexapi.SessionInfo
	view    *rexapi.View
	win     int // previewed window index
	current bool
}

// viewOf is the session's view; the current session's is always fresh.
func (s *swSession) viewOf(a *App) *rexapi.View {
	if s.current {
		return a.view
	}
	return s.view
}

type swRow struct {
	s       *swSession // nil for a directory or the "new session" row
	dir     *swDir     // set for a directory
	matches []int      // rune indexes of the label that matched
	score   int
}

const openAnim = 110 * time.Millisecond

// openSwitcher shows the switcher. With windows set, it starts on the
// current session with its windows to pick from, as tmux's choose-window.
func (a *App) openSwitcher(windows bool) {
	if old, ok := a.overlay.(*switcher); ok {
		old.close(a)
	}
	sw := &switcher{opened: time.Now(), previews: map[string]*pane.Pane{}, attached: map[string]bool{}}
	a.overlay = sw
	// Animate the panel growing in.
	for d := 16 * time.Millisecond; d <= openAnim+16*time.Millisecond; d += 16 * time.Millisecond {
		time.AfterFunc(d, a.markDirty)
	}
	cur := &swSession{info: rexapi.SessionInfo{SessionID: a.sessionID, Label: a.view.Label}, view: a.view, current: true}
	cur.win = max(0, a.windowIndex(a.view.ActiveWindowID))
	sw.sessions = []*swSession{cur}
	a.loadDirs(sw)
	sw.filter()
	if windows {
		// Start on the window after the current one, as a quick toggle.
		if n := len(a.view.Windows); n > 1 {
			cur.win = (cur.win + 1) % n
		}
	}

	// List sessions and read their views. Reading another session's view
	// needs session.attach_all, which only starts events; it changes
	// nothing for other clients.
	go func() {
		ss := a.sessions()
		a.ensureAttachAll()
		type res struct {
			id string
			v  *rexapi.View
		}
		views := make(chan res, len(ss))
		for _, s := range ss {
			if s.SessionID == a.sessionID {
				views <- res{s.SessionID, nil}
				continue
			}
			go func(id string) {
				var v rexapi.View
				if err := a.api.Call(bg(), "session.view", map[string]any{"session_id": id}, &v); err != nil {
					views <- res{id, nil}
					return
				}
				views <- res{id, &v}
			}(s.SessionID)
		}
		got := map[string]*rexapi.View{}
		for range ss {
			r := <-views
			got[r.id] = r.v
		}
		a.post(func() {
			if a.overlay != sw {
				return
			}
			var list []*swSession
			for _, s := range ss {
				if s.SessionID == a.sessionID {
					cur.info = s
					list = append(list, cur)
					continue
				}
				e := &swSession{info: s, view: got[s.SessionID]}
				a.readCwds(sw, s.SessionID, e.view)
				if e.view != nil {
					e.win = max(0, indexOfWindow(e.view, e.view.ActiveWindowID))
				}
				list = append(list, e)
			}
			sw.sessions = list
			sw.loaded = true
			key := "s:" + a.sessionID
			if len(sw.rows) > 0 {
				key = sw.rowKey()
			}
			sw.filter()
			sw.selectKey(key)
			sw.preview(a)
			a.needDraw = true
		})
	}()
}

func indexOfWindow(v *rexapi.View, id string) int {
	for i, w := range v.Windows {
		if w.WindowID == id {
			return i
		}
	}
	return -1
}

// ensureAttachAll lets this connection read every session.
func (a *App) ensureAttachAll() {
	if a.attachedAll {
		return
	}
	if err := a.api.Call(bg(), "session.attach_all", map[string]any{"event_scope": "session"}, nil); err == nil {
		a.attachedAll = true
	}
}

// fuzzy matches q as a subsequence of s, ignoring case. It returns the
// matched rune indexes and a score: higher for matches that start words
// and run together.
func fuzzy(q []rune, s string) ([]int, int, bool) {
	if len(q) == 0 {
		return nil, 0, true
	}
	rs := []rune(s)
	var idx []int
	score := 0
	j := 0
	prev := -2
	for i := 0; i < len(rs) && j < len(q); i++ {
		if unicode.ToLower(rs[i]) != unicode.ToLower(q[j]) {
			continue
		}
		idx = append(idx, i)
		switch {
		case i == prev+1:
			score += 5
		case i == 0 || !unicode.IsLetter(rs[i-1]) && !unicode.IsDigit(rs[i-1]):
			score += 4
		default:
			score++
		}
		prev = i
		j++
	}
	if j < len(q) {
		return nil, 0, false
	}
	if len(idx) > 0 && idx[0] == 0 {
		score += 3
	}
	return idx, score, true
}

func (sw *switcher) filter() {
	sw.rows = sw.rows[:0]
	exact := false
	for _, s := range sw.sessions {
		m, score, ok := fuzzy(sw.query, s.info.Label)
		if !ok {
			continue
		}
		if strings.EqualFold(s.info.Label, string(sw.query)) {
			exact = true
		}
		sw.rows = append(sw.rows, swRow{s: s, matches: m, score: score})
	}
	if len(sw.query) > 0 {
		// Best matches first; the order of sessions breaks ties.
		for i := 1; i < len(sw.rows); i++ {
			for j := i; j > 0 && sw.rows[j].score > sw.rows[j-1].score; j-- {
				sw.rows[j], sw.rows[j-1] = sw.rows[j-1], sw.rows[j]
			}
		}
		if len(sw.rows) < fewSessions {
			sw.rows = append(sw.rows, sw.filterDirs()...)
		}
		if !exact && strings.TrimSpace(string(sw.query)) != "" {
			sw.rows = append(sw.rows, swRow{})
		}
	}
	if sw.sel >= len(sw.rows) {
		sw.sel = max(0, len(sw.rows)-1)
	}
}

func (sw *switcher) selectSession(id string) {
	for i, r := range sw.rows {
		if r.s != nil && r.s.info.SessionID == id {
			sw.sel = i
			return
		}
	}
}

func (sw *switcher) selected() *swSession {
	if sw.sel < len(sw.rows) {
		return sw.rows[sw.sel].s
	}
	return nil
}

// preview starts mirrors for the selected session's previewed window.
func (sw *switcher) preview(a *App) {
	s := sw.selected()
	if s == nil || s.current || s.view == nil || s.win >= len(s.view.Windows) {
		return
	}
	id := s.info.SessionID
	w := s.view.Windows[s.win]
	start := func() {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if sw.previews[b.BlockID] == nil && (b.CreatorName == "" || b.CreatorName == "com.superlogical.terminal") {
					sw.previews[b.BlockID] = pane.Start(a.api, id, b.BlockID, a.markDirty)
				}
			}
		}
	}
	a.pollProcNames(id, s.view)
	if sw.attached[id] {
		start()
		return
	}
	sw.attached[id] = true
	// Streaming a block needs session.attach. TRex claims nothing.
	a.call("session.attach", map[string]any{"session_id": id}, func(_ json.RawMessage, err error) {
		if err != nil || a.overlay != sw {
			return
		}
		start()
	})
}

// close stops previews and detaches from sessions attached only for them.
func (sw *switcher) close(a *App) {
	for id, p := range sw.previews {
		go p.Close()
		delete(sw.previews, id)
	}
	for id := range sw.attached {
		if id != a.sessionID {
			a.call("session.detach", map[string]any{"session_id": id}, func(json.RawMessage, error) {})
		}
	}
	sw.attached = map[string]bool{}
	if a.overlay == sw {
		a.overlay = nil
	}
}

func (sw *switcher) selView(a *App) *rexapi.View {
	if s := sw.selected(); s != nil {
		return s.viewOf(a)
	}
	return nil
}

func (sw *switcher) fullscreen() bool { return false }

func (sw *switcher) key(a *App, k input.Key) bool {
	ctrl := k.Mods&input.Ctrl != 0
	s := sw.selected()
	switch {
	case k.Name == "esc" || ctrl && (k.Unshifted == 'c' || k.Unshifted == 'g'):
		sw.close(a)
	case k.Name == "enter":
		sw.choose(a)
	case k.Name == "up" || ctrl && (k.Unshifted == 'p' || k.Unshifted == 'k'):
		if sw.sel > 0 {
			sw.sel--
			sw.preview(a)
		}
	case k.Name == "down" || ctrl && (k.Unshifted == 'n' || k.Unshifted == 'j'):
		if sw.sel < len(sw.rows)-1 {
			sw.sel++
			sw.preview(a)
		}
	case k.Name == "left" || k.Name == "tab" && k.Mods&input.Shift != 0:
		if v := sw.selView(a); v != nil && len(v.Windows) > 0 {
			s.win = (s.win - 1 + len(v.Windows)) % len(v.Windows)
			sw.preview(a)
		}
	case k.Name == "right" || k.Name == "tab":
		if v := sw.selView(a); v != nil && len(v.Windows) > 0 {
			s.win = (s.win + 1) % len(v.Windows)
			sw.preview(a)
		}
	case k.Name == "backspace":
		if len(sw.query) > 0 {
			sw.query = sw.query[:len(sw.query)-1]
			sw.refilter(a)
		}
	case ctrl && (k.Unshifted == 'u' || k.Unshifted == 'w'):
		sw.query = nil
		sw.refilter(a)
	case ctrl && k.Unshifted == 'x':
		if s == nil {
			return true
		}
		id, label := s.info.SessionID, s.info.Label
		sw.close(a)
		a.confirm("kill-session "+label+"? (y/n)", func() {
			a.call("session.destroy", map[string]any{"session_id": id, "undoable": true}, nil)
		})
	case ctrl && k.Unshifted == 'r':
		if s == nil {
			return true
		}
		id, label := s.info.SessionID, s.info.Label
		sw.close(a)
		a.openPrompt("(rename-session) ", label, func(name string) {
			a.call("session.set_label", map[string]any{"session_id": id, "label": name}, nil)
		})
	case k.Text != "" && k.Mods&(input.Ctrl|input.Alt|input.Super) == 0:
		sw.query = append(sw.query, []rune(k.Text)...)
		sw.refilter(a)
	}
	a.needDraw = true
	return true
}

func (sw *switcher) refilter(a *App) {
	var keep string
	if s := sw.selected(); s != nil {
		keep = s.info.SessionID
	}
	sw.filter()
	if len(sw.query) > 0 {
		sw.sel = 0 // the best match
	} else if keep != "" {
		sw.selectSession(keep)
	}
	sw.preview(a)
}

func (sw *switcher) choose(a *App) {
	if sw.sel >= len(sw.rows) {
		return
	}
	r := sw.rows[sw.sel]
	if r.dir != nil {
		sw.openDir(a, *r.dir)
		return
	}
	if r.s == nil {
		name := strings.TrimSpace(string(sw.query))
		sw.close(a)
		a.newSession(name)
		return
	}
	s := r.s
	var winID string
	if v := s.viewOf(a); v != nil && s.win < len(v.Windows) {
		winID = v.Windows[s.win].WindowID
	}
	sw.close(a)
	if !s.current {
		a.switchSession(s.info.SessionID)
	}
	if winID != "" && winID != a.view.ActiveWindowID {
		a.call("session.focus_window", a.sess("window_id", winID), nil)
	}
}

// panelRect is where the panel goes, growing in while it opens.
func (sw *switcher) panelRect(area layout.Rect) layout.Rect {
	w := min(area.W-4, max(64, area.W*4/5))
	h := min(area.H-2, max(14, area.H*7/10))
	if w < 30 || h < 8 {
		w, h = area.W, area.H
	}
	if t := time.Since(sw.opened); t < openAnim {
		f := 0.85 + 0.15*float64(t)/float64(openAnim)
		w, h = int(float64(w)*f), int(float64(h)*f)
	}
	return layout.Rect{X: area.X + (area.W-w)/2, Y: area.Y + (area.H-h)/2, W: w, H: h}
}

func (sw *switcher) draw(a *App, g *screen.Grid, area layout.Rect) {
	// Dim the session behind the panel.
	for y := area.Y; y < area.Y+area.H; y++ {
		for x := area.X; x < area.X+area.W; x++ {
			if c := g.At(x, y); c != nil {
				c.Style.Attrs |= screen.Faint
				c.Style.Attrs &^= screen.Bold
			}
		}
	}
	r := sw.panelRect(area)
	g.Fill(r.X, r.Y, r.W, r.H, screen.Cell{Width: 1})
	box(g, r, styleFrame)
	g.Text(r.X+2, r.Y, r.X+r.W-2, " Sessions ", styleAccentB)
	count := fmt.Sprintf(" %d sessions ", len(sw.sessions))
	if !sw.loaded {
		count = " … "
	}
	g.Text(r.X+r.W-2-screen.StringWidth(count), r.Y, r.X+r.W-1, count, styleHint)

	in := layout.Rect{X: r.X + 2, Y: r.Y + 1, W: r.W - 4, H: r.H - 2}
	// Query line.
	x := g.Text(in.X, in.Y, in.X+in.W, "❯ ", styleAccentB)
	if len(sw.query) == 0 {
		g.Text(x, in.Y, in.X+in.W, "type to filter", styleHint)
	} else {
		x = g.Text(x, in.Y, in.X+in.W, string(sw.query), screen.Style{Attrs: screen.Bold})
	}
	sw.cursorX, sw.cursorY = x, in.Y
	g.Text(in.X, in.Y+1, in.X+in.W, strings.Repeat("─", in.W), styleFrame)

	body := layout.Rect{X: in.X, Y: in.Y + 2, W: in.W, H: in.H - 3}
	listW := min(max(22, body.W*3/10), 36)
	if body.W < 50 {
		listW = body.W
	}
	sw.drawList(a, g, layout.Rect{X: body.X, Y: body.Y, W: listW, H: body.H})
	if body.W-listW-2 >= 20 {
		sw.drawPreview(a, g, layout.Rect{X: body.X + listW + 2, Y: body.Y, W: body.W - listW - 2, H: body.H})
	}
	hint := "↑↓ select  ←→ window  ↵ switch  ^R rename  ^X kill  esc close"
	if screen.StringWidth(hint) > in.W {
		hint = "↑↓ ←→ ↵  ^R ^X  esc"
	}
	g.Text(in.X, in.Y+in.H-1, in.X+in.W, hint, styleHint)
}

func (sw *switcher) drawList(a *App, g *screen.Grid, r layout.Rect) {
	top := 0
	if sw.sel >= r.H {
		top = sw.sel - r.H + 1
	}
	for i := 0; i < r.H && top+i < len(sw.rows); i++ {
		row := sw.rows[top+i]
		y := r.Y + i
		selected := top+i == sw.sel
		if selected {
			g.Text(r.X, y, r.X+1, "▌", styleAccentB)
		}
		base := screen.Style{}
		if selected {
			base = styleRowSel
		}
		if row.dir != nil {
			sw.drawDir(g, layout.Rect{X: r.X, Y: y, W: r.W, H: 1}, row, base)
			continue
		}
		if row.s == nil {
			g.Text(r.X+2, y, r.X+r.W, "+ new session “"+strings.TrimSpace(string(sw.query))+"”", styleAccent)
			continue
		}
		s := row.s
		mark := "  "
		if s.current {
			mark = "● "
		}
		x := g.Text(r.X+2, y, r.X+r.W, mark, styleAccent)
		// The label, with the letters that matched the filter lit up.
		label := []rune(s.info.Label)
		matched := map[int]bool{}
		for _, m := range row.matches {
			matched[m] = true
		}
		meta := ""
		if v := s.viewOf(a); v != nil {
			meta = fmt.Sprintf("%d win", len(v.Windows))
		}
		maxX := r.X + r.W - screen.StringWidth(meta) - 1
		for ci, ch := range label {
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
		if meta != "" {
			g.Text(r.X+r.W-screen.StringWidth(meta), y, r.X+r.W, meta, styleHint)
		}
	}
	if len(sw.rows) == 0 {
		g.Text(r.X+2, r.Y, r.X+r.W, "no sessions", styleHint)
	}
}

func (sw *switcher) drawPreview(a *App, g *screen.Grid, r layout.Rect) {
	s := sw.selected()
	if s == nil {
		if sw.sel < len(sw.rows) {
			msg := "↵ creates a session with one shell"
			if d := sw.rows[sw.sel].dir; d != nil {
				msg = "↵ opens a session in " + shortPath(d.path, max(10, r.W-24))
			}
			g.Text(r.X+(r.W-screen.StringWidth(msg))/2, r.Y+r.H/2, r.X+r.W, msg, styleHint)
		}
		return
	}
	view := s.viewOf(a)
	if view == nil {
		g.Text(r.X+(r.W-1)/2, r.Y+r.H/2, r.X+r.W, "…", styleHint)
		return
	}
	if len(view.Windows) == 0 {
		msg := "no windows"
		g.Text(r.X+(r.W-len(msg))/2, r.Y+r.H/2, r.X+r.W, msg, styleHint)
		return
	}
	// Window tabs.
	x := r.X
	for i, w := range view.Windows {
		label := fmt.Sprintf(" %d %s ", i, screen.Truncate(a.windowName(w), 30))
		st := styleTab
		if i == s.win {
			st = styleTabActive
		}
		if x+screen.StringWidth(label) > r.X+r.W {
			g.Text(x, r.Y, r.X+r.W, "…", styleHint)
			break
		}
		x = g.Text(x, r.Y, r.X+r.W, label, st)
		x++
	}
	// The window in miniature: its real layout, each pane showing its
	// live content around the cursor.
	frame := layout.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	box(g, frame, styleFrame)
	inner := layout.Rect{X: frame.X + 1, Y: frame.Y + 1, W: frame.W - 2, H: frame.H - 2}
	if inner.W < 4 || inner.H < 2 {
		return
	}
	w := view.Windows[min(s.win, len(view.Windows)-1)]
	lw := layout.Build(&w, inner)
	for i := range lw.Panes {
		lp := &lw.Panes[i]
		if lp.Floating {
			box(g, lp.Frame, styleFrame)
		}
		p := a.panes[lp.BlockID]
		if !s.current {
			p = sw.previews[lp.BlockID]
		}
		if p == nil {
			continue
		}
		if ready, _, _ := p.Status(); !ready {
			g.Text(lp.Rect.X+max(0, lp.Rect.W/2-1), lp.Rect.Y+lp.Rect.H/2, lp.Rect.X+lp.Rect.W, "…", styleHint)
			continue
		}
		p.DrawTail(g, lp.Rect.X, lp.Rect.Y, lp.Rect.W, lp.Rect.H)
	}
	a.drawSeparators(g, lw, w.FocusedBlockID)
	// Join separators to the frame.
	for y := inner.Y; y < inner.Y+inner.H; y++ {
		if lw.IsSep(inner.X, y) {
			g.Set(frame.X, y, screen.Cell{Text: "├", Width: 1, Style: styleFrame})
		}
		if lw.IsSep(inner.X+inner.W-1, y) {
			g.Set(frame.X+frame.W-1, y, screen.Cell{Text: "┤", Width: 1, Style: styleFrame})
		}
	}
	for x := inner.X; x < inner.X+inner.W; x++ {
		if lw.IsSep(x, inner.Y) {
			g.Set(x, frame.Y, screen.Cell{Text: "┬", Width: 1, Style: styleFrame})
		}
		if lw.IsSep(x, inner.Y+inner.H-1) {
			g.Set(x, frame.Y+frame.H-1, screen.Cell{Text: "┴", Width: 1, Style: styleFrame})
		}
	}
}

// windowName is what to call a window: its label, or, while it has
// Rex's default label (such as "Window 89abcdef"), the program running in
// its focused pane, as tmux names windows after what runs in them.
func (a *App) windowName(w rexapi.Window) string {
	if w.Label != "" && !defaultLabel.MatchString(w.Label) {
		return w.Label
	}
	dir := ""
	if bi := a.blocks[w.FocusedBlockID]; bi != nil {
		dir = dirName(bi.cwd)
	}
	proc := a.procNames[w.FocusedBlockID]
	switch {
	case dir != "" && proc != "":
		return dir + " - " + proc
	case proc != "":
		return proc
	case dir != "":
		return dir
	}
	if w.Label != "" {
		return w.Label
	}
	return "window"
}

// dirName is the last part of a directory, ~ for home, cut so the program
// after it in a window name still shows.
func dirName(cwd string) string {
	if cwd == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(cwd) == filepath.Clean(home) {
		return "~"
	}
	base := filepath.Base(cwd)
	if base == "." {
		return ""
	}
	if r := []rune(base); len(r) > 16 {
		base = string(r[:15]) + "…"
	}
	return base
}

var defaultLabel = regexp.MustCompile(`^Window [0-9a-f]{8}$`)

// box draws a rounded frame.
func box(g *screen.Grid, r layout.Rect, st screen.Style) {
	if r.W < 2 || r.H < 2 {
		return
	}
	for x := r.X + 1; x < r.X+r.W-1; x++ {
		g.Set(x, r.Y, screen.Cell{Text: "─", Width: 1, Style: st})
		g.Set(x, r.Y+r.H-1, screen.Cell{Text: "─", Width: 1, Style: st})
	}
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		g.Set(r.X, y, screen.Cell{Text: "│", Width: 1, Style: st})
		g.Set(r.X+r.W-1, y, screen.Cell{Text: "│", Width: 1, Style: st})
	}
	g.Set(r.X, r.Y, screen.Cell{Text: "╭", Width: 1, Style: st})
	g.Set(r.X+r.W-1, r.Y, screen.Cell{Text: "╮", Width: 1, Style: st})
	g.Set(r.X, r.Y+r.H-1, screen.Cell{Text: "╰", Width: 1, Style: st})
	g.Set(r.X+r.W-1, r.Y+r.H-1, screen.Cell{Text: "╯", Width: 1, Style: st})
}

// bg is a context for calls made off the main loop.
func bg() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	time.AfterFunc(10*time.Second, cancel)
	return ctx
}
