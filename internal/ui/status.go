package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"trex/internal/rexapi"
	"trex/internal/screen"
)

// The status line, in the switcher's style: no bar, pills for the session,
// the active window and modes, quiet grey for the rest, and live badges
// from what Rex knows about each pane.

// glyphs are the characters the status line is drawn with.
type glyphSet struct {
	capL, capR string // pill edges
	branch     string
	spinner    []string
}

var glyphs = func() glyphSet {
	g := glyphSet{capL: "▐", capR: "▌", branch: "⎇", spinner: strings.Split("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏", "")}
	if os.Getenv("TREX_GLYPHS") == "nerd" {
		g.capL, g.capR, g.branch = "", "", ""
	}
	return g
}()

var (
	stGrey     = screen.Style{FG: screen.Palette(8)}
	stText     = screen.Style{}
	stAccent   = screen.Style{FG: screen.Palette(5), Attrs: screen.Bold}
	pillAccent = screen.Palette(5)
	pillGrey   = screen.Palette(8)
	pillYellow = screen.Palette(3)
	pillBlue   = screen.Palette(4)
	pillCyan   = screen.Palette(6)
	pillRed    = screen.Palette(1)
	stYellow   = screen.Style{FG: screen.Palette(3), Attrs: screen.Bold}
	stGreen    = screen.Style{FG: screen.Palette(2)}
	stRed      = screen.Style{FG: screen.Palette(1), Attrs: screen.Bold}
	stBlue     = screen.Style{FG: screen.Palette(4)}
)

// blockInfo is what block events say about one pane.
type blockInfo struct {
	proc     string
	cwd      string
	status   map[string]progStatus // OSC 7501 records by ID
	progress *progStatus           // OSC 9;4
	ports    []int
	lastRank int // the badge rank last seen, to notice what newly needs the user
}

type progStatus struct {
	State    string `json:"state"`
	Kind     string `json:"kind"`
	Progress *int   `json:"progress"`
	App      string `json:"effective_app"`
	Msg      string `json:"msg"`
}

func (a *App) info(block string) *blockInfo {
	bi := a.blocks[block]
	if bi == nil {
		bi = &blockInfo{status: map[string]progStatus{}}
		a.blocks[block] = bi
	}
	return bi
}

// statusEvent records a block event the status line shows. It reports
// whether the event was one.
func (a *App) statusEvent(be rexapi.BlockEvent) bool {
	switch be.Name {
	case "process_changed":
		var p struct {
			Foreground *struct {
				procInfo
				Cwd string `json:"cwd"`
			} `json:"foreground"`
		}
		json.Unmarshal(be.Payload, &p)
		bi := a.info(be.BlockID)
		if p.Foreground != nil {
			bi.proc = p.Foreground.label()
			bi.cwd = p.Foreground.Cwd
			if bi.proc != "" {
				a.procNames[be.BlockID] = bi.proc
			}
		}
	case "program_status_changed":
		var p struct {
			ID     string     `json:"id"`
			Record progStatus `json:"record"`
		}
		json.Unmarshal(be.Payload, &p)
		a.info(be.BlockID).status[p.ID] = p.Record
	case "program_status_removed":
		var p struct {
			IDs []string `json:"ids"`
		}
		json.Unmarshal(be.Payload, &p)
		for _, id := range p.IDs {
			delete(a.info(be.BlockID).status, id)
		}
	case "progress_report":
		var p progStatus
		json.Unmarshal(be.Payload, &p)
		bi := a.info(be.BlockID)
		if p.State == "remove" || p.State == "" {
			bi.progress = nil
		} else {
			bi.progress = &p
		}
	case "ports_changed":
		a.setPorts(be.BlockID, be.Payload)
	case "child_exited":
		bi := a.info(be.BlockID)
		bi.status = map[string]progStatus{}
		bi.progress = nil
		bi.ports = nil
		return false // the pane also redraws its exit
	default:
		return false
	}
	switch be.Name {
	case "program_status_changed", "program_status_removed", "progress_report":
		a.attention(be.BlockID)
	}
	a.needDraw = true
	return true
}

func (a *App) setPorts(block string, raw json.RawMessage) {
	var p struct {
		Ports []struct {
			Port     int    `json:"port"`
			Protocol string `json:"protocol"`
		} `json:"ports"`
	}
	json.Unmarshal(raw, &p)
	bi := a.info(block)
	bi.ports = bi.ports[:0]
	for _, pt := range p.Ports {
		if pt.Protocol == "" || pt.Protocol == "tcp" {
			bi.ports = append(bi.ports, pt.Port)
		}
	}
}

// fetchBlockState reads a new pane's listening ports and program status,
// which events only report when they change.
func (a *App) fetchBlockState(block string) {
	a.call("com.superlogical.terminal.ports", a.sess("block_id", block), func(raw json.RawMessage, err error) {
		if err == nil {
			a.setPorts(block, raw)
			a.needDraw = true
		}
	})
	a.call("com.superlogical.terminal.program_status", a.sess("block_id", block), func(raw json.RawMessage, err error) {
		if err != nil {
			return
		}
		var r struct {
			Records []struct {
				ID string `json:"id"`
				progStatus
			} `json:"records"`
		}
		json.Unmarshal(raw, &r)
		bi := a.info(block)
		for _, rec := range r.Records {
			if _, seen := bi.status[rec.ID]; !seen {
				bi.status[rec.ID] = rec.progStatus
			}
		}
		a.needDraw = true
	})
}

// badge is a window's most urgent state, as a short mark.
type badge struct {
	text  string
	style screen.Style
	rank  int
	spin  bool
}

// blockBadge is the most urgent state one pane reports, and its first
// listening port. showDone keeps a finished state, which only matters
// where the user isn't looking.
func (a *App) blockBadge(block string, showDone bool) (badge, int) {
	var best badge
	consider := func(b badge) {
		if b.rank > best.rank {
			best = b
		}
	}
	bi := a.blocks[block]
	if bi == nil {
		return best, 0
	}
	for _, st := range bi.status {
		switch st.State {
		case "blocked":
			consider(badge{text: "●", style: stYellow, rank: 5})
		case "error":
			consider(badge{text: "✗", style: stRed, rank: 4})
		case "working":
			consider(badge{text: pct(st.Progress), style: stBlue, rank: 3, spin: true})
		case "done":
			if showDone {
				consider(badge{text: "✓", style: stGreen, rank: 2})
			}
		}
	}
	if p := bi.progress; p != nil {
		switch p.State {
		case "error":
			consider(badge{text: "✗", style: stRed, rank: 4})
		case "set", "indeterminate":
			consider(badge{text: pct(p.Progress), style: stBlue, rank: 3, spin: true})
		}
	}
	port := 0
	if len(bi.ports) > 0 {
		port = bi.ports[0]
	}
	return best, port
}

func (a *App) windowBadges(w rexapi.Window, active bool) []badge {
	var best badge
	port := 0
	for _, l := range w.Layers {
		for _, blk := range l.Blocks {
			b, pt := a.blockBadge(blk.BlockID, !active)
			if b.rank > best.rank {
				best = b
			}
			if port == 0 {
				port = pt
			}
		}
	}
	var out []badge
	if best.rank > 0 {
		out = append(out, best)
	}
	if a.bells[w.WindowID] {
		out = append(out, badge{text: "!", style: stRed})
	}
	if w.TiledZoomedBlockID != "" || w.ZoomedBlockID != "" {
		out = append(out, badge{text: "⤢", style: stGrey})
	}
	if port != 0 {
		out = append(out, badge{text: fmt.Sprintf(":%d", port), style: stGrey})
	}
	return out
}

func pct(p *int) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%d%%", *p)
}

// spinFrame is the spinner's current frame.
func spinFrame() string {
	f := glyphs.spinner
	return f[int(time.Now().UnixMilli()/90)%len(f)]
}

// pill draws text on a colored background with rounded-off edges.
func pill(g *screen.Grid, x, y, maxX int, text string, bg screen.Color) int {
	edge := screen.Style{FG: bg}
	body := screen.Style{FG: screen.Palette(0), BG: bg, Attrs: screen.Bold}
	need := screen.StringWidth(text) + 4
	if x+need > maxX {
		return x
	}
	x = g.Text(x, y, maxX, glyphs.capL, edge)
	x = g.Text(x, y, maxX, " "+text+" ", body)
	return g.Text(x, y, maxX, glyphs.capR, edge)
}

func pillWidth(text string) int { return screen.StringWidth(text) + 4 }

// shortPath shows a directory the way prompts do: ~ for home, and only
// the last few parts when it is long.
func shortPath(p string, max int) string {
	if home, err := os.UserHomeDir(); err == nil && (p == home || strings.HasPrefix(p, home+"/")) {
		p = "~" + strings.TrimPrefix(p, home)
	}
	for screen.StringWidth(p) > max {
		parts := strings.Split(p, "/")
		if len(parts) <= 2 {
			return screen.Truncate(p, max)
		}
		p = "…/" + strings.Join(parts[2:], "/")
		if parts[0] == "…" {
			p = "…/" + strings.Join(parts[2:], "/")
		}
	}
	return p
}

// gitBranch reads the branch of the repository holding dir, without
// running git. It only works for panes on this machine.
func (a *App) gitBranch(dir string) string {
	if dir == "" {
		return ""
	}
	if c, ok := a.branchCache[dir]; ok && time.Since(c.at) < 3*time.Second {
		return c.branch
	}
	branch := ""
	for d := dir; ; d = filepath.Dir(d) {
		head := filepath.Join(d, ".git", "HEAD")
		if fi, err := os.Stat(filepath.Join(d, ".git")); err == nil && !fi.IsDir() {
			// A worktree: .git is a file naming the real git dir.
			if b, err := os.ReadFile(filepath.Join(d, ".git")); err == nil {
				gd := strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir:"))
				if !filepath.IsAbs(gd) {
					gd = filepath.Join(d, gd)
				}
				head = filepath.Join(gd, "HEAD")
			}
		}
		if b, err := os.ReadFile(head); err == nil {
			s := strings.TrimSpace(string(b))
			if strings.HasPrefix(s, "ref: refs/heads/") {
				branch = strings.TrimPrefix(s, "ref: refs/heads/")
			} else if len(s) >= 7 {
				branch = s[:7] // detached
			}
			break
		}
		if d == "/" || d == "." {
			break
		}
	}
	a.branchCache[dir] = branchEntry{branch: branch, at: time.Now()}
	return branch
}

type branchEntry struct {
	branch string
	at     time.Time
}

// isLocal reports whether a block runs on this machine, so TRex can look
// at its files.
func (a *App) isLocal(win *rexapi.Window, block string) bool {
	if a.api.Server.Socket == "" || a.hostID == "" || win == nil {
		return false
	}
	b := win.Block(block)
	return b != nil && b.HostID == a.hostID
}

// statusItem is one clickable window name in the status line.
type statusItem struct {
	x0, x1 int
	window string
}

var lastStatus []statusItem

func (a *App) drawStatus(g *screen.Grid) (screen.Cursor, bool) {
	y := a.H - 1
	if y < 0 {
		return screen.Cursor{}, false
	}
	g.Fill(0, y, a.W, 1, screen.Cell{Width: 1})
	lastStatus = lastStatus[:0]
	if pr, ok := a.overlay.(*prompt); ok {
		return pr.drawLine(g, y), true
	}

	// Right side first; the windows get what is left.
	right := a.statusRight()
	rw := 0
	for _, s := range right {
		rw += s.width() + 1
	}
	if rw > a.W/2 {
		right, rw = nil, 0
	}

	x := 0
	label := ""
	if a.view != nil {
		label = a.view.Label
	}
	x = pill(g, x, y, a.W, screen.Truncate(label, 24), pillAccent)
	x++
	maxX := a.W - rw - 1

	if a.message != "" {
		bg := pillBlue
		if a.msgErr {
			bg = pillRed
		}
		msg := screen.Truncate(a.message, max(0, maxX-x-4))
		pill(g, x, y, maxX, msg, bg)
	} else if a.view != nil {
		a.drawWindowList(g, x, y, maxX)
	}

	rx := a.W - rw
	for _, s := range right {
		rx = s.draw(g, rx, y, a.W) + 1
	}
	return screen.Cursor{}, false
}

// drawWindowList draws the window tabs from x to maxX, scrolled so the
// active one shows.
func (a *App) drawWindowList(g *screen.Grid, x, y, maxX int) {
	type tab struct {
		w      rexapi.Window
		text   string
		badges []badge
		width  int
		active bool
	}
	var tabs []tab
	activeIdx := 0
	for i, w := range a.view.Windows {
		active := w.WindowID == a.view.ActiveWindowID
		t := tab{w: w, active: active, text: fmt.Sprintf("%d %s", i, screen.Truncate(a.windowName(w), 20))}
		t.badges = a.windowBadges(w, active)
		t.width = screen.StringWidth(t.text) + 2
		if active {
			t.width = pillWidth(t.text)
		}
		for _, b := range t.badges {
			t.width += 1 + badgeWidth(b)
		}
		if active {
			activeIdx = i
		}
		tabs = append(tabs, t)
	}
	// Scroll: start so the active tab fits.
	start := 0
	for {
		used := 0
		for i := start; i <= activeIdx && i < len(tabs); i++ {
			used += tabs[i].width + 1
		}
		if used <= maxX-x-2 || start >= activeIdx {
			break
		}
		start++
	}
	if start > 0 {
		x = g.Text(x, y, maxX, "‹ ", stGrey)
	}
	for i := start; i < len(tabs); i++ {
		t := tabs[i]
		if x+t.width > maxX-1 {
			g.Text(x, y, maxX, "›", stGrey)
			break
		}
		x0 := x
		if t.active {
			x = pill(g, x, y, maxX, t.text, pillGrey)
		} else {
			x = g.Text(x, y, maxX, " "+t.text, stGrey)
		}
		for _, b := range t.badges {
			x = g.Text(x, y, maxX, " ", stText)
			x = drawBadge(g, x, y, maxX, b)
		}
		lastStatus = append(lastStatus, statusItem{x0, x, t.w.WindowID})
		x++
	}
}

func badgeWidth(b badge) int {
	n := screen.StringWidth(b.text)
	if b.spin {
		n++
		if b.text != "" {
			n++
		}
	}
	return n
}

func drawBadge(g *screen.Grid, x, y, maxX int, b badge) int {
	if b.spin {
		x = g.Text(x, y, maxX, spinFrame(), b.style)
		if b.text != "" {
			x = g.Text(x, y, maxX, " "+b.text, b.style)
		}
		return x
	}
	return g.Text(x, y, maxX, b.text, b.style)
}

// segment is one item on the right of the status line.
type segment struct {
	text   string
	style  screen.Style
	pill   screen.Color
	isPill bool
}

func (s segment) width() int {
	if s.isPill {
		return pillWidth(s.text)
	}
	return screen.StringWidth(s.text)
}

func (s segment) draw(g *screen.Grid, x, y, maxX int) int {
	if s.isPill {
		return pill(g, x, y, maxX, s.text, s.pill)
	}
	return g.Text(x, y, maxX, s.text, s.style)
}

func (a *App) statusRight() []segment {
	var out []segment
	if len(a.prefix) > 0 {
		out = append(out, segment{text: strings.Join(a.prefixRaw, " "), pill: pillYellow, isPill: true})
	}
	if a.mode != "" {
		out = append(out, segment{text: strings.ToUpper(a.mode), pill: pillBlue, isPill: true})
	}
	if a.copy != nil {
		out = append(out, segment{text: "COPY", pill: pillCyan, isPill: true})
	}
	win := a.activeWindow()
	focused := a.focusedBlock()
	if bi := a.blocks[focused]; bi != nil && bi.cwd != "" {
		out = append(out, segment{text: shortPath(bi.cwd, 32), style: stText})
		if a.isLocal(win, focused) {
			if br := a.gitBranch(bi.cwd); br != "" {
				out = append(out, segment{text: glyphs.branch + " " + screen.Truncate(br, 24), style: stAccent})
			}
		}
	}
	if a.api.Server.Socket == "" {
		out = append(out, segment{text: a.serverName(), style: stGrey})
	}
	out = append(out, segment{text: time.Now().Format("15:04"), style: stGrey})
	return out
}

func (a *App) serverName() string {
	s := strings.TrimPrefix(strings.TrimPrefix(a.api.Server.BaseURL, "wss://"), "ws://")
	if i := strings.IndexAny(s, ":/"); i > 0 {
		s = s[:i]
	}
	return s
}

// spinning reports whether any window shows a spinner, so the loop keeps
// drawing frames.
func (a *App) spinning() bool {
	if a.view == nil {
		return false
	}
	for _, w := range a.view.Windows {
		for _, b := range a.windowBadges(w, w.WindowID == a.view.ActiveWindowID) {
			if b.spin {
				return true
			}
		}
	}
	return false
}
