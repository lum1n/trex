package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

// Search across all panes (C-b /): a prompt takes a query, TRex reads
// every pane's screen and scrollback from the server with
// com.superlogical.terminal.format, and lists the lines that match as
// "session › window › pane: line". Enter goes to the pane and opens copy
// mode with the match selected. Tab, in the prompt or the list, switches
// between this session and every session.

const (
	searchChunk     = 256 << 10 // bytes per format or blob_read reply
	searchPaneLimit = 32 << 20  // stop reading a pane's text after this
	searchPaneHits  = 200       // newest hits kept per pane
	searchMaxHits   = 5000      // hits kept in all
	searchWorkers   = 4         // panes read at once
)

// searchMatch is one match of the query in a line, in runes.
type searchMatch struct {
	col, n int
}

// matchLine finds the query in line, ignoring case unless the query has
// an upper-case letter (smart case). Columns are rune indexes.
func matchLine(line, query string) []searchMatch {
	if query == "" {
		return nil
	}
	fold := strings.ToLower(query) == query
	lr, qr := []rune(line), []rune(query)
	if fold {
		lr = lowerRunes(lr)
		qr = lowerRunes(qr)
	}
	var out []searchMatch
	for i := 0; i+len(qr) <= len(lr); i++ {
		if runesAt(lr, qr, i) {
			out = append(out, searchMatch{col: i, n: len(qr)})
			i += len(qr) - 1
		}
	}
	return out
}

// lowerRunes lower-cases rune by rune, so indexes stay the same.
func lowerRunes(rs []rune) []rune {
	out := make([]rune, len(rs))
	for i, r := range rs {
		out[i] = unicode.ToLower(r)
	}
	return out
}

func runesAt(s, sub []rune, i int) bool {
	for j := range sub {
		if s[i+j] != sub[j] {
			return false
		}
	}
	return true
}

// textHit is a match in a pane's text.
type textHit struct {
	line    int    // line number in the pane's text
	text    string // the whole line
	col, n  int    // the match, in runes
	fromEnd int    // matches after this one in the pane
}

// findHits finds every match of query in text, one line per output line,
// and keeps the newest keep of them.
func findHits(text, query string, keep int) (hits []textHit, total int) {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		for _, m := range matchLine(l, query) {
			hits = append(hits, textHit{line: i, text: l, col: m.col, n: m.n})
		}
	}
	total = len(hits)
	for i := range hits {
		hits[i].fromEnd = total - 1 - i
	}
	if keep > 0 && len(hits) > keep {
		hits = hits[len(hits)-keep:]
	}
	return hits, total
}

// locateMatch finds a hit in the local mirror's rows: the match with
// fromEnd matches after it, counting from the bottom, since the mirror and
// the server agree on the newest lines even when their oldest history
// differs. A match that a wrapped line splits across two rows can't be
// found in rows, so the count can be off by those; the nearest match is
// used then.
func locateMatch(rows []string, query string, fromEnd int) (row, col, n int, ok bool) {
	type pos struct{ row, col, n int }
	var all []pos
	for y, l := range rows {
		for _, m := range matchLine(l, query) {
			all = append(all, pos{y, m.col, m.n})
		}
	}
	if len(all) == 0 {
		return 0, 0, 0, false
	}
	i := max(0, len(all)-1-fromEnd)
	p := all[i]
	return p.row, p.col, p.n, true
}

// searchTarget is a pane to search.
type searchTarget struct {
	session, sessionLabel string
	window, windowName    string
	block, paneName       string
	order                 [3]int // session, window, pane
}

// searchHit is a match to list.
type searchHit struct {
	searchTarget
	textHit
}

// searchAll is the list of hits.
type searchAll struct {
	query   string
	all     bool // every session, not only this one
	hits    []*searchHit
	panes   int // panes to read
	read    int // panes read so far
	total   int // matches found, including ones not kept
	failed  int
	loading bool // still listing sessions
	sel     int
	top     int
	moved   bool // the selection was moved: keep it on its hit as more arrive
	cancel  context.CancelFunc
}

// openSearchAll asks for a query, then searches. Tab in the prompt
// switches between this session and every session.
func (a *App) openSearchAll(query string, all bool) {
	if old, ok := a.overlay.(*searchAll); ok {
		old.close(a)
	}
	if query != "" {
		a.startSearchAll(query, all)
		return
	}
	label := func() string {
		if all {
			return "(search all sessions) "
		}
		return "(search session) "
	}
	a.openPrompt(label(), "", func(s string) {
		a.searchAllSessions = all
		if strings.TrimSpace(s) != "" {
			a.startSearchAll(s, all)
		}
	})
	if p, ok := a.overlay.(*prompt); ok {
		p.onTab = func() {
			all = !all
			p.label = label()
		}
	}
}

// startSearchAll opens the hit list and starts reading panes.
func (a *App) startSearchAll(query string, all bool) {
	if old, ok := a.overlay.(*searchAll); ok {
		old.stop()
	}
	ctx, cancel := context.WithCancel(context.Background())
	sa := &searchAll{query: query, all: all, cancel: cancel}
	a.overlay = sa
	a.needDraw = true
	if !all {
		sa.run(a, ctx, a.searchTargets([]rexapi.SessionInfo{{SessionID: a.sessionID, Label: a.view.Label}}, map[string]*rexapi.View{a.sessionID: a.view}))
		return
	}
	sa.loading = true
	go func() {
		var list struct {
			Sessions []rexapi.SessionInfo `json:"sessions"`
		}
		if err := a.api.Call(bg(), "session.list", nil, &list); err != nil {
			a.post(func() {
				if a.overlay == sa {
					sa.loading = false
					a.showError("session.list", err)
				}
			})
			return
		}
		// Reading another session needs session.attach_all, which only
		// starts events; it changes nothing for other clients.
		a.ensureAttachAll()
		views := map[string]*rexapi.View{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, s := range list.Sessions {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				var v rexapi.View
				if a.api.Call(bg(), "session.view", map[string]any{"session_id": id}, &v) == nil {
					mu.Lock()
					views[id] = &v
					mu.Unlock()
				}
			}(s.SessionID)
		}
		wg.Wait()
		a.post(func() {
			if a.overlay != sa {
				return
			}
			sa.loading = false
			views[a.sessionID] = a.view
			sa.run(a, ctx, a.searchTargets(list.Sessions, views))
		})
	}()
}

// searchTargets lists the terminal panes of the sessions, in order.
// Called on the main loop.
func (a *App) searchTargets(sessions []rexapi.SessionInfo, views map[string]*rexapi.View) []searchTarget {
	var out []searchTarget
	for si, s := range sessions {
		v := views[s.SessionID]
		if v == nil {
			continue
		}
		label := s.Label
		if s.SessionID == a.sessionID && a.view != nil {
			label = a.view.Label
		}
		for wi, w := range v.Windows {
			wname := a.windowName(w)
			for pi, b := range paneOrder(w) {
				if b.CreatorName != "" && b.CreatorName != "com.superlogical.terminal" {
					continue
				}
				out = append(out, searchTarget{
					session: s.SessionID, sessionLabel: label,
					window: w.WindowID, windowName: wname,
					block: b.BlockID, paneName: a.searchPaneName(pi, b),
					order: [3]int{si, wi, pi},
				})
			}
		}
	}
	return out
}

// paneOrder lists a window's blocks in the order display-panes numbers
// them, then any the layout doesn't place, such as a hidden popup.
func paneOrder(w rexapi.Window) []rexapi.Block {
	unzoomed := w
	unzoomed.ZoomedBlockID, unzoomed.TiledZoomedBlockID = "", ""
	lw := layout.Build(&unzoomed, layout.Rect{W: 400, H: 200})
	seen := map[string]bool{}
	var out []rexapi.Block
	for _, p := range lw.Panes {
		if b := w.Block(p.BlockID); b != nil && !seen[b.BlockID] {
			seen[b.BlockID] = true
			out = append(out, *b)
		}
	}
	for _, l := range w.Layers {
		for _, b := range l.Blocks {
			if !seen[b.BlockID] {
				seen[b.BlockID] = true
				out = append(out, b)
			}
		}
	}
	return out
}

// searchPaneName is the pane's number, with its label or program.
func (a *App) searchPaneName(i int, b rexapi.Block) string {
	name := b.Label
	if name == "" {
		name = a.procNames[b.BlockID]
	}
	if name == "" {
		return fmt.Sprint(i)
	}
	return fmt.Sprintf("%d %s", i, screen.Truncate(name, 20))
}

// run reads the targets' text a few at a time and adds their hits.
func (sa *searchAll) run(a *App, ctx context.Context, targets []searchTarget) {
	sa.panes = len(targets)
	query := sa.query
	sem := make(chan struct{}, searchWorkers)
	for _, t := range targets {
		go func(t searchTarget) {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			text, err := fetchScrollback(ctx, a.api, t.session, t.block)
			<-sem
			if ctx.Err() != nil {
				return
			}
			var hits []textHit
			total := 0
			if err == nil {
				hits, total = findHits(text, query, searchPaneHits)
			} else {
				logf("search: %s: %v", t.block, err)
			}
			a.post(func() {
				if a.overlay != sa {
					return
				}
				sa.read++
				if err != nil {
					sa.failed++
				}
				sa.total += total
				sa.add(t, hits)
				a.needDraw = true
			})
		}(t)
	}
}

// fetchScrollback reads a pane's screen and scrollback as plain text,
// with wrapped lines joined: the first part from format, the rest with
// blob_read.
func fetchScrollback(ctx context.Context, api *rexapi.Client, session, block string) (string, error) {
	call := func(method string, args, out any) error {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return api.Block(cctx, session, block, method, args, out)
	}
	var first struct {
		Content string `json:"content"`
		ID      int64  `json:"id"`
		EOF     *bool  `json:"eof"`
	}
	err := call("com.superlogical.terminal.format", map[string]any{
		"format": "text", "trim": true, "unwrap": true, "max_bytes": searchChunk,
	}, &first)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(first.Content)
	if first.ID == 0 || first.EOF != nil && *first.EOF {
		return b.String(), nil
	}
	id := first.ID
	for b.Len() < searchPaneLimit {
		var part struct {
			ID   int64  `json:"id"`
			Data string `json:"data"`
			EOF  bool   `json:"eof"`
		}
		if err := call("com.superlogical.terminal.blob_read", map[string]any{
			"id": id, "offset": b.Len(), "max_bytes": searchChunk,
		}, &part); err != nil {
			// Search what arrived rather than nothing.
			return b.String(), nil
		}
		if part.ID != 0 {
			id = part.ID
		}
		b.WriteString(part.Data)
		if part.EOF || part.Data == "" {
			break
		}
	}
	return b.String(), nil
}

// add puts a pane's hits into the list, in session, window, pane and
// line order. Until the selection is moved it stays on the first hit;
// after that it stays on the hit it was on.
func (sa *searchAll) add(t searchTarget, hits []textHit) {
	var cur *searchHit
	if sa.moved && sa.sel < len(sa.hits) {
		cur = sa.hits[sa.sel]
	}
	for _, h := range hits {
		if len(sa.hits) >= searchMaxHits {
			break
		}
		sa.hits = append(sa.hits, &searchHit{searchTarget: t, textHit: h})
	}
	sort.SliceStable(sa.hits, func(i, j int) bool {
		a, b := sa.hits[i], sa.hits[j]
		if a.order != b.order {
			for k := range a.order {
				if a.order[k] != b.order[k] {
					return a.order[k] < b.order[k]
				}
			}
		}
		if a.line != b.line {
			return a.line < b.line
		}
		return a.col < b.col
	})
	sa.sel = 0
	if cur != nil {
		for i, h := range sa.hits {
			if h == cur {
				sa.sel = i
			}
		}
	}
}

func (sa *searchAll) stop() {
	if sa.cancel != nil {
		sa.cancel()
	}
}

func (sa *searchAll) close(a *App) {
	sa.stop()
	if a.overlay == sa {
		a.overlay = nil
	}
}

func (sa *searchAll) fullscreen() bool { return true }

func (sa *searchAll) key(a *App, k input.Key) bool {
	ctrl := k.Mods&input.Ctrl != 0
	page := max(1, a.area().H-2)
	prev := sa.sel
	defer func() {
		if sa.sel != prev {
			sa.moved = true
		}
	}()
	switch {
	case k.Name == "esc" || k.Text == "q" || ctrl && (k.Unshifted == 'c' || k.Unshifted == 'g'):
		sa.close(a)
	case k.Name == "enter":
		if sa.sel < len(sa.hits) {
			h := *sa.hits[sa.sel]
			sa.close(a)
			a.jumpToHit(h, sa.query)
		}
	case k.Name == "tab":
		a.searchAllSessions = !sa.all
		a.startSearchAll(sa.query, !sa.all)
	case k.Text == "/":
		sa.close(a)
		all := sa.all
		a.openSearchAll("", all)
		if p, ok := a.overlay.(*prompt); ok {
			p.text = []rune(sa.query)
			p.pos = len(p.text)
		}
	case k.Name == "up" || k.Text == "k" || ctrl && (k.Unshifted == 'p' || k.Unshifted == 'k'):
		sa.sel = max(0, sa.sel-1)
	case k.Name == "down" || k.Text == "j" || ctrl && (k.Unshifted == 'n' || k.Unshifted == 'j'):
		sa.sel = max(0, min(len(sa.hits)-1, sa.sel+1))
	case k.Name == "pageup" || ctrl && k.Unshifted == 'b':
		sa.sel = max(0, sa.sel-page)
	case k.Name == "pagedown" || ctrl && k.Unshifted == 'f':
		sa.sel = max(0, min(len(sa.hits)-1, sa.sel+page))
	case k.Name == "home" || k.Text == "g":
		sa.sel = 0
	case k.Name == "end" || k.Text == "G":
		sa.sel = max(0, len(sa.hits)-1)
	}
	a.needDraw = true
	return true
}

func (sa *searchAll) draw(a *App, g *screen.Grid, area layout.Rect) {
	if area.H < 2 || area.W < 10 {
		return
	}
	scope := "this session"
	if sa.all {
		scope = "all sessions"
	}
	x := pill(g, area.X, area.Y, area.X+area.W, "search "+scope, pillAccent) + 1
	x = g.Text(x, area.Y, area.X+area.W, "“"+sa.query+"” ", screen.Style{Attrs: screen.Bold})
	status := fmt.Sprintf("%d hits in %d panes", sa.total, sa.panes)
	switch {
	case sa.loading:
		status = "listing sessions…"
	case sa.read < sa.panes:
		status = fmt.Sprintf("%d hits · reading %d/%d panes…", sa.total, sa.read, sa.panes)
	}
	if sa.failed > 0 {
		status += fmt.Sprintf(" · %d unreadable", sa.failed)
	}
	if sa.total > len(sa.hits) {
		status += fmt.Sprintf(" · showing %d", len(sa.hits))
	}
	g.Text(x, area.Y, area.X+area.W, status, styleHint)
	help := "↵ go  tab all/this session  / new search  esc close"
	if sa.all {
		help = "↵ go  tab this session  / new search  esc close"
	}
	bottom := area.Y + area.H - 1
	g.Text(area.X, bottom, area.X+area.W, screen.Truncate(help, area.W), styleHint)

	listY, h := area.Y+1, area.H-2
	if len(sa.hits) == 0 {
		if !sa.loading && sa.read == sa.panes {
			g.Text(area.X+2, listY+1, area.X+area.W, "no matches", styleHint)
		}
		return
	}
	sa.sel = max(0, min(sa.sel, len(sa.hits)-1))
	if sa.sel < sa.top {
		sa.top = sa.sel
	}
	if sa.sel >= sa.top+h {
		sa.top = sa.sel - h + 1
	}
	for i := 0; i < h && sa.top+i < len(sa.hits); i++ {
		idx := sa.top + i
		sa.drawHit(g, sa.hits[idx], area.X, listY+i, area.X+area.W, idx == sa.sel)
	}
}

func (sa *searchAll) drawHit(g *screen.Grid, h *searchHit, x0, y, maxX int, selected bool) {
	base := screen.Style{}
	if selected {
		base = styleRowSel
		g.Text(x0, y, maxX, "▌", styleAccentB)
	}
	where := screen.Truncate(h.sessionLabel, 20) + " › " + screen.Truncate(h.windowName, 24) + " › " + h.paneName + ": "
	x := g.Text(x0+2, y, maxX, where, styleHint)
	line := []rune(h.text)
	for i, r := range line {
		if r < 0x20 || r == 0x7f {
			line[i] = ' '
		}
	}
	// Show the match even in a long line: start a little before it.
	avail := maxX - x
	start := 0
	if screen.StringWidth(string(line[:h.col])) > avail/3 {
		start = h.col - avail/4
		for start < h.col && screen.StringWidth(string(line[start:h.col])) > avail/3 {
			start++
		}
		start = max(0, start)
		x = g.Text(x, y, maxX, "…", styleHint)
	}
	end := min(len(line), h.col+h.n)
	x = g.Text(x, y, maxX, string(line[start:h.col]), base)
	x = g.Text(x, y, maxX, string(line[h.col:end]), styleAccentB)
	g.Text(x, y, maxX, string(line[end:]), base)
}

// searchJump is a hit to show in copy mode once its pane is focused and
// its mirror has the screen.
type searchJump struct {
	block   string
	query   string
	fromEnd int
	until   time.Time
}

// jumpToHit goes to the hit's session and pane, then opens copy mode
// there with the match selected.
func (a *App) jumpToHit(h searchHit, query string) {
	if h.session != a.sessionID {
		a.switchSession(h.session)
		if a.sessionID != h.session {
			return
		}
	}
	if a.view.Window(h.window) == nil && a.windowOf(h.block) == "" {
		a.showErrorText("search: that pane is gone")
		return
	}
	if a.focusedBlock() != h.block {
		a.call("session.focus_block", a.sess("block_id", h.block), nil)
	}
	a.jump = &searchJump{block: h.block, query: query, fromEnd: h.fromEnd, until: time.Now().Add(5 * time.Second)}
	a.tryJump()
}

// tryJump finishes a pending jump when it can; the main loop calls it
// before each draw.
func (a *App) tryJump() {
	j := a.jump
	if j == nil {
		return
	}
	if time.Now().After(j.until) {
		a.jump = nil
		a.showErrorText("search: the pane didn't open in time")
		return
	}
	if a.focusedBlock() != j.block {
		return
	}
	p := a.panes[j.block]
	if p == nil {
		return
	}
	if ready, _, _ := p.Status(); !ready {
		return
	}
	a.jump = nil
	a.exitCopy()
	a.enterCopy()
	c := a.copy
	if c == nil {
		return
	}
	rows := p.Lines()
	row, col, n, ok := locateMatch(rows, j.query, j.fromEnd)
	if !ok {
		a.showErrorText("search: “" + j.query + "” is no longer in the pane")
		return
	}
	// n and N in copy mode go on to the next matches.
	if r := []rune(rows[row]); col+n <= len(r) {
		c.search = string(r[col : col+n])
	}
	c.jump(a, col, row)
	c.startSelection(a, false)
	c.jump(a, col+n-1, row)
}
