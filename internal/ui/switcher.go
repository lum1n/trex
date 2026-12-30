package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"trex/internal/hosts"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/pane"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

// switcher is TRex's session and window switcher: a floating panel over
// the dimmed session, with a fuzzy filter, a session list grouped by host,
// and a live miniature of the selected session's window.
type switcher struct {
	query    []rune
	hosts    []*swHost               // the local server first, then by label
	byHost   map[string][]*swSession // host key -> its sessions, in order
	sessions []*swSession            // every session, in host order
	rows     []swRow                 // filtered, in order
	sel      int
	opened   time.Time
	loaded   bool
	previews map[string]*pane.Pane     // block -> mirror, for other sessions
	attached map[string]*rexapi.Client // host key + session -> its connection, attached for previews
	dirs     []swDir                   // the sessionizer's directories

	cursorX, cursorY int // the query's text cursor, after a draw
}

// swHost is one Rex server in the switcher.
type swHost struct {
	key     string
	label   string // empty for the local server
	local   bool
	current bool // TRex is attached to a session on it
	state   hosts.State
	err     string
	client  *rexapi.Client // the directory's connection; unused when current
	loading bool
	loaded  bool
}

func (h *swHost) name() string {
	if h.local {
		return "local"
	}
	return h.label
}

func (h *swHost) reachable() bool { return h.current || h.state == hosts.Up && h.client != nil }

// api is the connection to reach the host by: TRex's own for the current
// host, else the host list's.
func (h *swHost) api(a *App) *rexapi.Client {
	if h.current || h.client == nil {
		return a.api
	}
	return h.client
}

type swSession struct {
	info    rexapi.SessionInfo
	view    *rexapi.View
	win     int // previewed window index
	current bool
	host    *swHost
}

// viewOf is the session's view; the current session's is always fresh.
func (s *swSession) viewOf(a *App) *rexapi.View {
	if s.current {
		return a.view
	}
	return s.view
}

type swRowKind int

const (
	rowSession swRowKind = iota
	rowNew               // "+ new session" on host
	rowHeader            // a host's name; not selectable
	rowNote              // a line about the host above, such as its error
	rowDir               // a sessionizer directory on the current host
)

type swRow struct {
	kind    swRowKind
	s       *swSession
	host    *swHost
	dir     *swDir // set for a directory
	matches []int  // rune indexes of the label (or directory name) that matched
	score   int
}

func (r swRow) selectable() bool {
	return r.kind == rowSession || r.kind == rowNew || r.kind == rowDir
}

const openAnim = 110 * time.Millisecond

// openSwitcher shows the switcher. With windows set, it starts on the
// current session with its windows to pick from, as tmux's choose-window.
func (a *App) openSwitcher(windows bool) {
	if old, ok := a.overlay.(*switcher); ok {
		old.close(a)
	}
	sw := &switcher{opened: time.Now(), previews: map[string]*pane.Pane{}, attached: map[string]*rexapi.Client{}, byHost: map[string][]*swSession{}}
	a.overlay = sw
	// Animate the panel growing in.
	for d := 16 * time.Millisecond; d <= openAnim+16*time.Millisecond; d += 16 * time.Millisecond {
		time.AfterFunc(d, a.markDirty)
	}
	sw.syncHosts(a)
	curHost := sw.host(a.hostKey)
	cur := &swSession{info: rexapi.SessionInfo{SessionID: a.sessionID, Label: a.view.Label}, view: a.view, current: true, host: curHost}
	cur.win = max(0, a.windowIndex(a.view.ActiveWindowID))
	sw.byHost[curHost.key] = []*swSession{cur}
	sw.rebuild()
	a.loadDirs(sw)
	sw.filter()
	sw.selectSession(curHost.key, a.sessionID)
	if windows {
		// Start on the window after the current one, as a quick toggle.
		if n := len(a.view.Windows); n > 1 {
			cur.win = (cur.win + 1) % n
		}
	}
	if a.hosts != nil {
		a.hosts.Refresh() // redial hosts that were down
	}

	// List sessions and read their views. Reading another session's view
	// needs session.attach_all, which only starts events; it changes
	// nothing for other clients.
	curHost.loading = true
	go func() {
		ss := a.sessions()
		a.ensureAttachAll()
		got := readViews(a.api, ss, a.sessionID)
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
				e := newSwSession(s, got[s.SessionID], curHost)
				a.readCwds(sw, s.SessionID, e.view)
				list = append(list, e)
			}
			curHost.loading, curHost.loaded = false, true
			sw.loaded = true
			sw.setSessions(a, curHost, list)
		})
	}()
	for _, h := range sw.hosts {
		sw.loadHost(a, h)
	}
}

func newSwSession(info rexapi.SessionInfo, v *rexapi.View, h *swHost) *swSession {
	e := &swSession{info: info, view: v, host: h}
	if v != nil {
		e.win = max(0, indexOfWindow(v, v.ActiveWindowID))
	}
	return e
}

// readViews reads every session's view but skip's, in parallel.
func readViews(api *rexapi.Client, ss []rexapi.SessionInfo, skip string) map[string]*rexapi.View {
	type res struct {
		id string
		v  *rexapi.View
	}
	views := make(chan res, len(ss))
	for _, s := range ss {
		if s.SessionID == skip {
			views <- res{s.SessionID, nil}
			continue
		}
		go func(id string) {
			var v rexapi.View
			if err := api.Call(bg(), "session.view", map[string]any{"session_id": id}, &v); err != nil {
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
	return got
}

// loadHost lists a reachable host's sessions and views, once.
func (sw *switcher) loadHost(a *App, h *swHost) {
	if h.current || h.loading || h.loaded || !h.reachable() {
		return
	}
	h.loading = true
	c := h.client
	go func() {
		var list struct {
			Sessions []rexapi.SessionInfo `json:"sessions"`
		}
		err := c.Call(bg(), "session.list", nil, &list)
		var got map[string]*rexapi.View
		if err == nil {
			c.Call(bg(), "session.attach_all", map[string]any{"event_scope": "session"}, nil)
			got = readViews(c, list.Sessions, "")
		}
		a.post(func() {
			h.loading = false
			if a.overlay != sw {
				return
			}
			if err != nil {
				h.err = err.Error()
				h.state = hosts.Down
				sw.setSessions(a, h, nil)
				return
			}
			h.loaded = true
			var ss []*swSession
			for _, s := range list.Sessions {
				ss = append(ss, newSwSession(s, got[s.SessionID], h))
			}
			sw.setSessions(a, h, ss)
		})
	}()
}

// setSessions replaces a host's sessions, keeping the selection.
func (sw *switcher) setSessions(a *App, h *swHost, ss []*swSession) {
	selHost, selID := sw.selectedKey()
	sw.byHost[h.key] = ss
	sw.rebuild()
	sw.filter()
	if len(sw.query) > 0 {
		sw.selectBest()
	} else if selID != "" {
		sw.selectSession(selHost, selID)
	}
	sw.preview(a)
	a.needDraw = true
}

// syncHosts reads the host list into the switcher, keeping what it knows
// about hosts it already has.
func (sw *switcher) syncHosts(a *App) {
	old := map[string]*swHost{}
	for _, h := range sw.hosts {
		old[h.key] = h
	}
	var list []hosts.Host
	if a.hosts != nil {
		list = a.hosts.Hosts()
	}
	found := false
	var out []*swHost
	for _, d := range list {
		h := old[d.ID]
		if h == nil {
			h = &swHost{key: d.ID}
		}
		h.label, h.local = d.Label, d.Local
		h.current = d.ID == a.hostKey
		if !h.current {
			if h.client != d.Client {
				h.loaded = false
			}
			h.state, h.client = d.State, d.Client
			if d.State != hosts.Up || h.err == "" {
				h.err = d.Err
			}
		}
		found = found || h.current
		out = append(out, h)
	}
	if !found {
		// The list hasn't loaded yet, or doesn't have the current host.
		h := old[a.hostKey]
		if h == nil {
			h = &swHost{key: a.hostKey, label: a.hostLabel, local: a.hostLabel == "", current: true}
		}
		if h.local || len(out) == 0 {
			out = append([]*swHost{h}, out...)
		} else {
			out = append(out[:1:1], append([]*swHost{h}, out[1:]...)...)
		}
	}
	sw.hosts = out
	keep := map[string]bool{}
	for _, h := range out {
		keep[h.key] = true
	}
	for k := range sw.byHost {
		if !keep[k] {
			delete(sw.byHost, k)
		}
	}
}

// hostsChanged follows the host list while the switcher is open.
func (sw *switcher) hostsChanged(a *App) {
	selHost, selID := sw.selectedKey()
	sw.syncHosts(a)
	for _, h := range sw.hosts {
		if !h.reachable() && !h.current {
			delete(sw.byHost, h.key)
		}
		sw.loadHost(a, h)
	}
	sw.rebuild()
	sw.filter()
	if selID != "" {
		sw.selectSession(selHost, selID)
	}
}

func (sw *switcher) host(key string) *swHost {
	for _, h := range sw.hosts {
		if h.key == key {
			return h
		}
	}
	return nil
}

// rebuild lists every session in host order.
func (sw *switcher) rebuild() {
	sw.sessions = sw.sessions[:0]
	for _, h := range sw.hosts {
		sw.sessions = append(sw.sessions, sw.byHost[h.key]...)
	}
}

// grouped reports whether there are other hosts, so rows go under host
// headers.
func (sw *switcher) grouped() bool { return len(sw.hosts) > 1 }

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

// filter lists the rows that match the query: per host, a header (when
// there are other hosts), the matching sessions, best first, and an offer
// to create the session when no session there has that name.
func (sw *switcher) filter() {
	sw.rows = sw.rows[:0]
	name := strings.TrimSpace(string(sw.query))
	for _, h := range sw.hosts {
		var rows []swRow
		exact := false
		for _, s := range sw.byHost[h.key] {
			m, score, ok := fuzzy(sw.query, s.info.Label)
			if !ok {
				continue
			}
			if strings.EqualFold(s.info.Label, name) {
				exact = true
			}
			rows = append(rows, swRow{kind: rowSession, s: s, host: h, matches: m, score: score})
		}
		if len(sw.query) > 0 {
			// Best matches first; the order of sessions breaks ties.
			for i := 1; i < len(rows); i++ {
				for j := i; j > 0 && rows[j].score > rows[j-1].score; j-- {
					rows[j], rows[j-1] = rows[j-1], rows[j]
				}
			}
		}
		if h.current && len(rows) < fewSessions {
			for _, d := range sw.filterDirs() {
				d.host = h
				rows = append(rows, d)
			}
		}
		offer := name != "" && !exact && h.reachable()
		if offer {
			rows = append(rows, swRow{kind: rowNew, host: h})
		}
		if !sw.grouped() {
			sw.rows = append(sw.rows, rows...)
			continue
		}
		if len(sw.query) > 0 && len(rows) == 0 {
			continue
		}
		sw.rows = append(sw.rows, swRow{kind: rowHeader, host: h})
		if !h.reachable() && h.err != "" {
			sw.rows = append(sw.rows, swRow{kind: rowNote, host: h})
		}
		sw.rows = append(sw.rows, rows...)
	}
	if sw.sel >= len(sw.rows) {
		sw.sel = max(0, len(sw.rows)-1)
	}
	if sw.sel < len(sw.rows) && !sw.rows[sw.sel].selectable() {
		sw.move(1)
		if !sw.rows[sw.sel].selectable() {
			sw.move(-1)
		}
	}
}

// move moves the selection by one selectable row, up or down.
func (sw *switcher) move(dir int) bool {
	for i := sw.sel + dir; i >= 0 && i < len(sw.rows); i += dir {
		if sw.rows[i].selectable() {
			sw.sel = i
			return true
		}
	}
	return false
}

// selectBest selects the best-scoring session, else the first offer.
func (sw *switcher) selectBest() {
	best, bestScore := -1, -1
	for i, r := range sw.rows {
		if r.kind == rowSession && r.score > bestScore {
			best, bestScore = i, r.score
		}
	}
	if best < 0 {
		for i, r := range sw.rows {
			if r.selectable() {
				best = i
				break
			}
		}
	}
	sw.sel = max(0, best)
}

func (sw *switcher) selectSession(host, id string) {
	for i, r := range sw.rows {
		if r.s != nil && r.s.info.SessionID == id && r.host.key == host {
			sw.sel = i
			return
		}
	}
}

// selectedKey is the selected session's host and ID.
func (sw *switcher) selectedKey() (string, string) {
	if s := sw.selected(); s != nil {
		return s.host.key, s.info.SessionID
	}
	return "", ""
}

func (sw *switcher) selected() *swSession {
	if sw.sel < len(sw.rows) {
		return sw.rows[sw.sel].s
	}
	return nil
}

func (sw *switcher) selectedRow() *swRow {
	if sw.sel < len(sw.rows) {
		return &sw.rows[sw.sel]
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
	api := s.host.api(a)
	w := s.view.Windows[s.win]
	start := func() {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if sw.previews[b.BlockID] == nil && (b.CreatorName == "" || b.CreatorName == "com.superlogical.terminal") {
					sw.previews[b.BlockID] = pane.Start(api, id, b.BlockID, a.markDirty)
				}
			}
		}
	}
	if s.host.current {
		a.pollProcNames(id, s.view)
	}
	key := s.host.key + "\x00" + id
	if _, ok := sw.attached[key]; ok {
		start()
		return
	}
	sw.attached[key] = api
	// Streaming a block needs session.attach. TRex claims nothing.
	go func() {
		err := api.Call(bg(), "session.attach", map[string]any{"session_id": id}, nil)
		a.post(func() {
			if err != nil || a.overlay != sw {
				return
			}
			start()
		})
	}()
}

// close stops previews and detaches from sessions attached only for them.
func (sw *switcher) close(a *App) {
	for id, p := range sw.previews {
		go p.Close()
		delete(sw.previews, id)
	}
	for key, api := range sw.attached {
		host, id, _ := strings.Cut(key, "\x00")
		if host == a.hostKey && id == a.sessionID {
			continue
		}
		p := map[string]any{"session_id": id}
		if api == a.api {
			// Send it now: TRex may attach to this very session next, and
			// a detach that arrived after that would undo it.
			api.Send("session.detach", p)
			continue
		}
		go api.Call(bg(), "session.detach", p, nil)
	}
	sw.attached = map[string]*rexapi.Client{}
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

// callOn runs a method on the session's host and shows its error.
func (sw *switcher) callOn(a *App, s *swSession, method string, payload map[string]any) {
	if s.host.current {
		a.call(method, payload, nil)
		return
	}
	api := s.host.api(a)
	go func() {
		err := api.Call(bg(), method, payload, nil)
		if err != nil {
			a.post(func() { a.showError(method, err) })
		}
	}()
}

func (sw *switcher) key(a *App, k input.Key) bool {
	ctrl := k.Mods&input.Ctrl != 0
	s := sw.selected()
	switch {
	case k.Name == "esc" || ctrl && (k.Unshifted == 'c' || k.Unshifted == 'g'):
		sw.close(a)
	case k.Name == "enter":
		sw.choose(a)
	case k.Name == "up" || ctrl && (k.Unshifted == 'p' || k.Unshifted == 'k'):
		if sw.move(-1) {
			sw.preview(a)
		}
	case k.Name == "down" || ctrl && (k.Unshifted == 'n' || k.Unshifted == 'j'):
		if sw.move(1) {
			sw.preview(a)
		}
	case k.Name == "pageup" || ctrl && k.Unshifted == 'b':
		moved := false
		for i := 0; i < pageStep(a); i++ {
			moved = sw.move(-1) || moved
		}
		if moved {
			sw.preview(a)
		}
	case k.Name == "pagedown" || ctrl && k.Unshifted == 'f':
		moved := false
		for i := 0; i < pageStep(a); i++ {
			moved = sw.move(1) || moved
		}
		if moved {
			sw.preview(a)
		}
	case k.Name == "home":
		sw.sel = 0
		if len(sw.rows) > 0 && !sw.rows[0].selectable() {
			sw.move(1)
		}
		sw.preview(a)
	case k.Name == "end":
		sw.sel = max(0, len(sw.rows)-1)
		for sw.sel > 0 && !sw.rows[sw.sel].selectable() {
			sw.sel--
		}
		sw.preview(a)
	case k.Name == "left" || ctrl && k.Unshifted == 'h' || k.Name == "tab" && k.Mods&input.Shift != 0:
		if v := sw.selView(a); v != nil && len(v.Windows) > 0 {
			s.win = (s.win - 1 + len(v.Windows)) % len(v.Windows)
			sw.preview(a)
		}
	case k.Name == "right" || ctrl && k.Unshifted == 'l' || k.Name == "tab":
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
		id, label := s.info.SessionID, sw.sessionName(s)
		sw.close(a)
		a.confirm("kill-session "+label+"? (y/n)", func() {
			sw.callOn(a, s, "session.destroy", map[string]any{"session_id": id, "undoable": true})
		})
	case ctrl && k.Unshifted == 'r':
		if s == nil {
			return true
		}
		id, label := s.info.SessionID, s.info.Label
		sw.close(a)
		a.openPrompt("(rename-session) ", label, func(name string) {
			sw.callOn(a, s, "session.set_label", map[string]any{"session_id": id, "label": name})
		})
	case k.Text != "" && k.Mods&(input.Ctrl|input.Alt|input.Super) == 0:
		sw.query = append(sw.query, []rune(k.Text)...)
		sw.refilter(a)
	}
	a.needDraw = true
	return true
}

// sessionName is a session's label, after its host's when that isn't the
// local server.
func (sw *switcher) sessionName(s *swSession) string {
	if s.host.local {
		return s.info.Label
	}
	return s.host.label + ":" + s.info.Label
}

func (sw *switcher) refilter(a *App) {
	selHost, selID := sw.selectedKey()
	sw.filter()
	if len(sw.query) > 0 {
		sw.selectBest()
	} else if selID != "" {
		sw.selectSession(selHost, selID)
	}
	sw.preview(a)
}

func (sw *switcher) choose(a *App) {
	r := sw.selectedRow()
	if r == nil || !r.selectable() {
		return
	}
	if r.kind == rowDir {
		sw.openDir(a, *r.dir)
		return
	}
	if r.kind == rowNew {
		name := strings.TrimSpace(string(sw.query))
		key := r.host.key
		sw.close(a)
		if key == a.hostKey {
			a.newSession(name)
		} else {
			a.newSessionOn(key, name)
		}
		return
	}
	s := r.s
	var winID string
	if v := s.viewOf(a); v != nil && s.win < len(v.Windows) {
		winID = v.Windows[s.win].WindowID
	}
	sw.close(a)
	if !s.host.current {
		a.switchHost(s.host.key, s.info.SessionID, winID)
		return
	}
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
	if n := len(sw.hosts); n > 1 {
		count = fmt.Sprintf(" %d sessions on %d hosts ", len(sw.sessions), n)
	}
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
	hint := "↑↓ ^J^K select  ←→ ^H^L window  ↵ switch  ^R rename  ^X kill  esc close"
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
		switch row.kind {
		case rowHeader:
			sw.drawHeader(g, r, y, row.host)
			continue
		case rowNote:
			// Unreachable: the error, greyed out.
			g.Text(r.X+2, y, r.X+r.W, screen.Truncate(row.host.err, r.W-2), styleOff)
			continue
		}
		selected := top+i == sw.sel
		if selected {
			g.Text(r.X, y, r.X+1, "▌", styleAccentB)
		}
		base := screen.Style{}
		if selected {
			base = styleRowSel
		}
		if row.kind == rowDir {
			sw.drawDir(g, layout.Rect{X: r.X, Y: y, W: r.W, H: 1}, row, base)
			continue
		}
		if row.kind == rowNew {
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

// styleOff is a host that can't be reached: greyed out.
var styleOff = screen.Style{FG: muted, Attrs: screen.Faint}

// drawHeader draws a host's name over its sessions: muted while it
// connects, greyed out when it can't be reached.
func (sw *switcher) drawHeader(g *screen.Grid, r layout.Rect, y int, h *swHost) {
	st := screen.Style{Attrs: screen.Bold}
	suffix := ""
	switch {
	case h.current:
		if h.loading {
			suffix = " …"
		}
	case h.state == hosts.Connecting || h.loading:
		st, suffix = styleHint, " …"
	case !h.reachable():
		st, suffix = styleOff, " · unreachable"
	}
	x := g.Text(r.X, y, r.X+r.W, h.name(), st)
	g.Text(x, y, r.X+r.W, suffix, styleOff)
}

func (sw *switcher) drawPreview(a *App, g *screen.Grid, r layout.Rect) {
	s := sw.selected()
	if s == nil {
		if row := sw.selectedRow(); row != nil && (row.kind == rowNew || row.kind == rowDir) {
			msg := "↵ creates a session with one shell"
			if row.kind == rowDir {
				msg = "↵ opens a session in " + shortPath(row.dir.path, max(10, r.W-24))
			} else if sw.grouped() {
				msg += " on " + row.host.name()
			}
			msg = screen.Truncate(msg, r.W)
			g.Text(r.X+max(0, (r.W-screen.StringWidth(msg))/2), r.Y+r.H/2, r.X+r.W, msg, styleHint)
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
	// Window tabs, scrolled so the selected one shows.
	labels := make([]string, len(view.Windows))
	for i, w := range view.Windows {
		labels[i] = fmt.Sprintf(" %d %s ", i, screen.Truncate(a.windowName(w), 30))
	}
	sel := min(s.win, len(labels)-1)
	first := 0
	for first < sel {
		need := 0
		for i := first; i <= sel; i++ {
			need += screen.StringWidth(labels[i]) + 1
		}
		if first > 0 {
			need += 2 // the "…" before
		}
		if need-1 <= r.W {
			break
		}
		first++
	}
	x := r.X
	if first > 0 {
		x = g.Text(x, r.Y, r.X+r.W, "… ", styleHint)
	}
	for i := first; i < len(labels); i++ {
		st := styleTab
		if i == sel {
			st = styleTabActive
		}
		if x+screen.StringWidth(labels[i]) > r.X+r.W {
			g.Text(r.X+r.W-1, r.Y, r.X+r.W, "…", styleHint)
			break
		}
		x = g.Text(x, r.Y, r.X+r.W, labels[i], st)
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
