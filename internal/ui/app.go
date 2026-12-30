// Package ui is TRex's attach client: it draws a Rex session in the
// terminal with tmux's look and handles keys, mouse and the prompts.
package ui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"trex/internal/actions"
	"trex/internal/hosts"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/pane"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

// Options configure an attach.
type Options struct {
	OwnMode string // take or request
	Layout  string // see layoutNames; empty reads TREX_LAYOUT

	// Info is the client description sent in hello, for new connections.
	Info map[string]string
	// Local is the server TRex started on, and LocalHostID its host_id.
	// Hosts with that host_id are left out of the host list.
	Local       rexapi.Server
	LocalHostID string
	// PathHostID is the host_id of blocks whose paths TRex may read on
	// this machine (git branches); empty when it can't tell.
	PathHostID string
	// Host is the label of the host the first session is on; empty for
	// the local server. HostKey is its entry's ID in the host list.
	Host, HostKey string
	// NoHosts turns off following the host list.
	NoHosts bool
}

// App is one attached client.
type App struct {
	api  *rexapi.Client
	opts Options

	sessionID string
	view      *rexapi.View
	seenRev   int64
	attachSeq int64
	fetching  bool
	refetch   bool

	panes map[string]*pane.Pane
	sizes map[string][2]int
	tried map[string]bool

	km     *actions.Keymap
	kmHash string

	in, out  *os.File
	oldState *term.State
	W, H     int
	cellW    int
	cellH    int
	renderer screen.Renderer

	calls     chan func()
	dirty     chan struct{}
	needDraw  bool
	lastDraw  time.Time
	drawTimer *time.Timer

	dec       input.Decoder
	prefix    []string // canonical keys of a sequence in progress
	prefixRaw []string // the same keys as the keymap spells them
	mode      string

	overlay     overlay
	copy        *copyMode
	message     string
	msgUntil    time.Time
	lastWindow  string
	curWindow   string
	bells       map[string]bool // window IDs with an unseen bell
	paste       string          // the paste buffer (copy mode, clipboard)
	drag        *drag
	mouseBtn    bool // a button is held over a pane that tracks the mouse
	lastLay     *layout.Window
	host        string
	exitMsg     string
	quit        chan error
	lay         string
	targets     []target
	winSlots    []winSlot // windows the tabs strip or rail drew, for dragging
	tabDrag     *tabDrag
	toasts      []*toast
	lastCursor  screen.Cursor
	prefixAt    time.Time
	theme       *theme
	attachedAll bool
	blocks      map[string]*blockInfo
	branchCache map[string]branchEntry
	hostID      string
	msgErr      bool
	spinTimer   *time.Timer
	procNames   map[string]string    // block -> foreground program
	procAsked   map[string]time.Time // block -> when we last asked
	themeSent   map[string]bool
	themeTimer  *time.Timer
	popups      map[string]string // session -> its popup shell's block

	hosts     *hosts.Directory // nil when not following the host list
	hostsCh   chan struct{}    // the host list or a host's state changed
	hostLabel string           // the current server's label; empty when local
	hostKey   string           // the current server's entry in the host list
	synced    map[string]bool  // window IDs with synchronize-panes on

	ctx          context.Context // lives as long as Attach
	reconnecting int             // attempt number while the connection is down, else 0
	stopRetry    func()          // ends the retries startReconnect began
	respawning   map[string]bool // exited block -> its replacement is under way
	dim          bool            // draw panes without focus faint
	jump         *searchJump     // a search hit to show once its pane is ready

	searchAllSessions bool // search-all last searched every session
}

// New makes an app on a connected client.
func New(api *rexapi.Client, opts Options) *App {
	if opts.OwnMode == "" {
		opts.OwnMode = "take"
	}
	host, _ := os.Hostname()
	if i := strings.IndexByte(host, '.'); i > 0 {
		host = host[:i]
	}
	lay := opts.Layout
	if !validLayout(lay) {
		lay = initialLayout()
	}
	return &App{
		lay:         lay,
		dim:         initialDim(),
		api:         api,
		opts:        opts,
		panes:       map[string]*pane.Pane{},
		sizes:       map[string][2]int{},
		tried:       map[string]bool{},
		bells:       map[string]bool{},
		calls:       make(chan func(), 256),
		procNames:   map[string]string{},
		blocks:      map[string]*blockInfo{},
		branchCache: map[string]branchEntry{},
		procAsked:   map[string]time.Time{},
		dirty:       make(chan struct{}, 1),
		quit:        make(chan error, 1),
		host:        host,
		in:          os.Stdin,
		out:         os.Stdout,
		hostsCh:     make(chan struct{}, 1),
		hostLabel:   opts.Host,
		hostKey:     hostKeyOr(opts.HostKey),
	}
}

func hostKeyOr(k string) string {
	if k == "" {
		return "local"
	}
	return k
}

// post runs fn on the main loop.
func (a *App) post(fn func()) {
	a.calls <- fn
}

// markDirty asks for a redraw; safe from any goroutine.
func (a *App) markDirty() {
	select {
	case a.dirty <- struct{}{}:
	default:
	}
}

// Attach attaches to a session and runs until detach. It returns the
// message to print after leaving the alternate screen.
func (a *App) Attach(ctx context.Context, sessionID string) (string, error) {
	if !term.IsTerminal(int(a.in.Fd())) {
		return "", errors.New("trex needs a terminal: stdin is not a tty")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.ctx = ctx
	if err := a.attach(ctx, sessionID); err != nil {
		return "", err
	}
	a.loadKeymap()
	if !a.opts.NoHosts {
		a.hosts = hosts.New(a.opts.Local, a.opts.LocalHostID, a.opts.Info, func() {
			select {
			case a.hostsCh <- struct{}{}:
			default:
			}
		})
		a.hosts.Start()
		defer a.hosts.Close()
	}

	st, err := term.MakeRaw(int(a.in.Fd()))
	if err != nil {
		return "", err
	}
	a.oldState = st
	a.updateSize()
	a.writeOut("\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1002h\x1b[?1006h\x1b[?2004h\x1b[?1004h\x1b[>1u")
	// Ask for the terminal's colors; the replies arrive as input.
	a.writeOut(themeQuery + paletteQuery())
	a.renderer.Sync = true
	defer a.restoreTTY()

	ttyIn := make(chan []byte, 64)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := a.in.Read(buf)
			if err != nil {
				close(ttyIn)
				return
			}
			b := make([]byte, n)
			copy(b, buf[:n])
			ttyIn <- b
		}
	}()
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(term)

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var escTimer <-chan time.Time

	a.syncPanes()
	a.needDraw = true
	for {
		if a.needDraw {
			a.drawMaybe()
		}
		// While a reconnect runs, the old connection's Done stays closed.
		var lost <-chan struct{}
		if a.reconnecting == 0 {
			lost = a.api.Done()
		}
		select {
		case b, ok := <-ttyIn:
			if !ok {
				a.leave("")
				return a.exitMsg, nil
			}
			a.handleInput(a.dec.Feed(b))
			escTimer = nil
			if a.dec.Pending() {
				escTimer = time.After(30 * time.Millisecond)
			}
		case <-escTimer:
			escTimer = nil
			a.handleInput(a.dec.Flush())
		case ev := <-a.api.Events():
			a.handleEvent(ev)
		case fn := <-a.calls:
			fn()
		case <-a.dirty:
			a.needDraw = true
		case <-a.hostsCh:
			if sw, ok := a.overlay.(*switcher); ok {
				sw.hostsChanged(a)
			}
			a.needDraw = true
		case <-winch:
			a.updateSize()
			a.renderer.Invalidate()
			a.syncPanes()
			a.needDraw = true
		case <-tick.C:
			if sw, ok := a.overlay.(*switcher); ok {
				if s := sw.selected(); s != nil && !s.current && s.host.current {
					a.pollProcNames(s.info.SessionID, s.view)
				}
			}
			if a.message != "" && time.Now().After(a.msgUntil) {
				a.message = ""
			}
			a.needDraw = true
		case <-lost:
			a.startReconnect()
		case <-term:
			a.leave("[terminated]")
		case err := <-a.quit:
			a.shutdown()
			return a.exitMsg, err
		}
	}
}

func (a *App) drawMaybe() {
	since := time.Since(a.lastDraw)
	const frame = 8 * time.Millisecond
	if since < frame {
		if a.drawTimer == nil {
			a.drawTimer = time.AfterFunc(frame-since, func() {
				a.post(func() { a.drawTimer = nil; a.needDraw = true })
			})
		}
		return
	}
	a.needDraw = false
	a.lastDraw = time.Now()
	a.tryJump()
	a.render()
	// Keep spinners turning.
	if a.spinTimer == nil && a.spinning() {
		a.spinTimer = time.AfterFunc(90*time.Millisecond, func() {
			a.post(func() { a.spinTimer = nil; a.needDraw = true })
		})
	}
}

func (a *App) writeOut(s string) {
	a.out.WriteString(s)
}

func (a *App) restoreTTY() {
	a.writeOut("\x1b[<u\x1b[?1004l\x1b[?2004l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[0m\x1b[0 q\x1b[?25h\x1b[?1049l")
	if a.oldState != nil {
		term.Restore(int(a.in.Fd()), a.oldState)
	}
}

func (a *App) updateSize() {
	w, h, err := term.GetSize(int(a.out.Fd()))
	if err != nil || w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	a.W, a.H = w, h
	a.cellW, a.cellH = 0, 0
	if ws, err := unix.IoctlGetWinsize(int(a.out.Fd()), unix.TIOCGWINSZ); err == nil && ws.Xpixel > 0 && ws.Ypixel > 0 {
		a.cellW, a.cellH = int(ws.Xpixel)/w, int(ws.Ypixel)/h
	}
}

func (a *App) call(method string, payload any, then func(json.RawMessage, error)) {
	p := a.api.Send(method, payload)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var raw json.RawMessage
		_, err := p.Wait(ctx, &raw)
		a.post(func() {
			if then != nil {
				then(raw, err)
			} else if err != nil {
				a.showError(method, err)
			}
		})
	}()
}

func (a *App) showError(what string, err error) {
	logf("error: %s: %v", what, err)
	if a.reconnecting > 0 {
		return // every call fails until the connection is back; the pill says so
	}
	var re *rexapi.Error
	if errors.As(err, &re) {
		a.showMessage(re.Message)
	} else {
		a.showMessage(what + ": " + err.Error())
	}
	a.msgErr = true
}

// showErrorText shows a message as an error.
func (a *App) showErrorText(s string) {
	a.showMessage(s)
	a.msgErr = true
}

func (a *App) showMessage(s string) {
	a.msgErr = false
	a.message = s
	a.msgUntil = time.Now().Add(3 * time.Second)
	a.needDraw = true
}

// sess builds a payload with session_id.
func (a *App) sess(kv ...any) map[string]any {
	m := map[string]any{"session_id": a.sessionID}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func (a *App) attach(ctx context.Context, sessionID string) error {
	var res struct {
		ClientID string      `json:"client_id"`
		View     rexapi.View `json:"view"`
	}
	seq, err := a.api.CallSeq(ctx, "session.attach", map[string]any{"session_id": sessionID}, &res)
	if err != nil {
		return err
	}
	a.sessionID = sessionID
	a.attachSeq = seq
	if a.hostID == "" {
		var st struct {
			HostID string `json:"host_id"`
		}
		if a.api.Call(ctx, "server.status", nil, &st) == nil {
			a.hostID = st.HostID
		}
	}
	v := res.View
	a.view = &v
	a.seenRev = v.Revision
	a.curWindow = v.ActiveWindowID
	a.own(nil)
	return nil
}

// own claims blocks: all of them when ids is nil.
func (a *App) own(ids []string) {
	p := a.sess("mode", a.opts.OwnMode)
	if ids != nil {
		if len(ids) == 0 {
			return
		}
		p["block_ids"] = ids
	}
	a.call("session.own_block", p, func(_ json.RawMessage, err error) {
		if err != nil && !rexapi.IsCode(err, "bad_request") {
			a.showError("own", err)
		}
	})
}

func (a *App) loadKeymap() {
	var res actions.KeymapResult
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.api.Call(ctx, "client.keymap", actions.Request(), &res); err != nil {
		a.km = actions.Fallback()
		a.showError("keymap", err)
		return
	}
	a.km = actions.NewKeymap(&res)
	a.kmHash = res.Config.Hash
	for _, d := range res.Diagnostics {
		if d.Severity == "error" {
			a.showErrorText("keymap: " + d.Message)
			break
		}
	}
}

func (a *App) handleEvent(ev rexapi.Event) {
	if ev.Seq <= a.attachSeq && ev.Session != "" {
		return
	}
	switch ev.Type {
	case "keymap_changed":
		var p struct {
			Hash string `json:"hash"`
		}
		json.Unmarshal(ev.Payload, &p)
		if p.Hash != a.kmHash {
			go func() {
				var res actions.KeymapResult
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				err := a.api.Call(ctx, "client.keymap", actions.Request(), &res)
				a.post(func() {
					if err != nil {
						a.showError("keymap", err)
						return
					}
					a.km = actions.NewKeymap(&res)
					a.kmHash = res.Config.Hash
					a.showMessage("Key bindings reloaded")
				})
			}()
		}
		return
	}
	if ev.Session == "" && a.handleClientRequest(ev.Type, ev.Payload) {
		return
	}
	if ev.Type == "block_event" {
		// Status from any attached session: the switcher shows other
		// sessions' windows too.
		var be rexapi.BlockEvent
		if json.Unmarshal(ev.Payload, &be) == nil && a.statusEvent(be) {
			return
		}
	}
	if ev.Session != a.sessionID {
		return
	}
	switch ev.Type {
	case "session_view_changed":
		var p struct {
			Revision int64 `json:"revision"`
		}
		json.Unmarshal(ev.Payload, &p)
		if p.Revision > a.seenRev {
			a.seenRev = p.Revision
			a.fetchView()
		}
	case "session_destroyed":
		a.sessionGone()
	case "block_created":
		// The view change that places it follows.
	case "block_event":
		var be rexapi.BlockEvent
		if json.Unmarshal(ev.Payload, &be) == nil {
			a.blockEvent(be)
		}
	}
}

func (a *App) sessionGone() {
	// tmux moves to another session when one ends; TRex does the same if
	// there is one, else exits.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var list struct {
		Sessions []rexapi.SessionInfo `json:"sessions"`
	}
	if err := a.api.Call(ctx, "session.list", nil, &list); err == nil {
		for _, s := range list.Sessions {
			if s.SessionID != a.sessionID {
				a.switchSession(s.SessionID)
				return
			}
		}
	}
	a.leave("[exited]")
}

func (a *App) blockEvent(be rexapi.BlockEvent) {
	switch be.Name {
	case "bell":
		w := a.windowOf(be.BlockID)
		if w != "" && w != a.view.ActiveWindowID {
			a.bells[w] = true
			a.needDraw = true
			a.pushToast("! bell in "+a.paneWhere(be.BlockID), pillRed, 5*time.Second, be.BlockID)
		} else if be.BlockID == a.focusedBlock() {
			a.writeOut("\a")
		}
	case "clipboard_written":
		var p struct {
			Text  string `json:"text"`
			ID    *int   `json:"id"`
			Bytes int    `json:"bytes"`
		}
		json.Unmarshal(be.Payload, &p)
		if p.Text != "" || p.Bytes == 0 {
			a.setClipboard(p.Text)
			return
		}
		if p.ID != nil {
			args := map[string]any{"id": *p.ID}
			go func() {
				var r struct {
					Content string `json:"content"`
					Text    string `json:"text"`
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := a.api.Block(ctx, a.sessionID, be.BlockID, "com.superlogical.terminal.clipboard_read", args, &r); err == nil {
					t := r.Text
					if t == "" {
						t = r.Content
					}
					a.post(func() { a.setClipboard(t) })
				}
			}()
		}
	case "desktop_notification":
		var p struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		json.Unmarshal(be.Payload, &p)
		// Pass it to the outer terminal (OSC 777), and show it.
		a.writeOut("\x1b]777;notify;" + clean(p.Title) + ";" + clean(p.Body) + "\x1b\\")
		msg := p.Body
		if p.Title != "" {
			msg = p.Title + ": " + p.Body
		}
		a.showMessage(msg)
	case "child_exited":
		a.snapshotResume(be.BlockID)
		a.needDraw = true
	}
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ';' {
			return ' '
		}
		return r
	}, s)
}

// setClipboard keeps text as the paste buffer and puts it on the outer
// terminal's clipboard with OSC 52.
func (a *App) setClipboard(text string) {
	a.paste = text
	a.writeOut("\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x1b\\")
}

func (a *App) fetchView() {
	if a.fetching {
		a.refetch = true
		return
	}
	a.fetching = true
	api, sid := a.api, a.sessionID
	a.call("session.view", a.sess(), func(raw json.RawMessage, err error) {
		a.fetching = false
		if a.api != api || a.sessionID != sid {
			// TRex switched sessions meanwhile: this is the old one's view.
		} else if err == nil {
			var v rexapi.View
			if json.Unmarshal(raw, &v) == nil {
				a.applyView(&v)
			}
		} else if rexapi.IsCode(err, "session_not_found") {
			a.sessionGone()
			return
		}
		if a.refetch {
			a.refetch = false
			a.fetchView()
		}
	})
}

func (a *App) applyView(v *rexapi.View) {
	if a.view != nil && v.Revision < a.view.Revision {
		return
	}
	if v.Revision > a.seenRev {
		a.seenRev = v.Revision
	}
	a.view = v
	if v.ActiveWindowID != a.curWindow {
		if a.curWindow != "" && v.Window(a.curWindow) != nil {
			a.lastWindow = a.curWindow
		}
		a.curWindow = v.ActiveWindowID
		delete(a.bells, v.ActiveWindowID)
	}
	if a.copy != nil && a.copy.block != a.focusedBlock() {
		a.exitCopy()
	}
	if hm, ok := a.overlay.(*hintMode); ok && hm.block != a.focusedBlock() {
		a.overlay = nil
	}
	a.syncPanes()
	a.needDraw = true
}

// syncPanes opens mirrors for new blocks, closes gone ones, claims new
// blocks and asks each for the size its place on screen has.
func (a *App) syncPanes() {
	if a.view == nil {
		return
	}
	live := map[string]bool{}
	var claim []string
	for _, w := range a.view.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				live[b.BlockID] = true
				if b.CreatorName != "" && b.CreatorName != "com.superlogical.terminal" {
					continue
				}
				if _, ok := a.panes[b.BlockID]; !ok {
					a.panes[b.BlockID] = pane.Start(a.api, a.sessionID, b.BlockID, a.markDirty)
					a.fetchBlockState(b.BlockID)
				}
				if b.Owner != a.api.ClientID && !a.tried[b.BlockID] {
					a.tried[b.BlockID] = true
					claim = append(claim, b.BlockID)
				}
			}
		}
	}
	for id, p := range a.panes {
		if !live[id] {
			delete(a.panes, id)
			delete(a.sizes, id)
			go p.Close()
		}
	}
	a.own(claim)
	a.sendTheme()
	area := a.area()
	for i := range a.view.Windows {
		w := a.view.Windows[i]
		// Size every pane by its place in the layout, zoom or not.
		unzoomed := w
		unzoomed.TiledZoomedBlockID = ""
		unzoomed.ZoomedBlockID = ""
		lw := layout.Build(&unzoomed, area)
		for _, p := range lw.Panes {
			a.requestSize(p.BlockID, p.Rect.W, p.Rect.H)
		}
		if w.TiledZoomedBlockID != "" {
			a.requestSize(w.TiledZoomedBlockID, area.W, area.H)
		}
		if w.ZoomedBlockID != "" && w.ZoomedBlockID != w.TiledZoomedBlockID {
			a.requestSize(w.ZoomedBlockID, area.W, area.H)
		}
	}
}

func (a *App) requestSize(block string, cols, rows int) {
	if cols < 1 || rows < 1 || a.panes[block] == nil {
		return
	}
	want := [2]int{cols, rows}
	if a.sizes[block] == want {
		return
	}
	a.sizes[block] = want
	args := map[string]any{"columns": cols, "rows": rows}
	if a.cellW > 0 && a.cellH > 0 {
		args["cell_width_px"] = a.cellW
		args["cell_height_px"] = a.cellH
	}
	a.call("com.superlogical.terminal.resize", a.sess("block_id", block, "args", args), func(_ json.RawMessage, err error) {
		if err != nil && !rexapi.IsCode(err, "not_found") {
			delete(a.sizes, block)
			a.showError("resize", err)
		}
	})
}

func (a *App) activeWindow() *rexapi.Window {
	return a.view.ActiveWindow()
}

func (a *App) focusedBlock() string {
	if w := a.activeWindow(); w != nil {
		return w.FocusedBlockID
	}
	return ""
}

func (a *App) windowOf(block string) string {
	for _, w := range a.view.Windows {
		if w.Block(block) != nil {
			return w.WindowID
		}
	}
	return ""
}

func (a *App) windowIndex(id string) int {
	for i, w := range a.view.Windows {
		if w.WindowID == id {
			return i
		}
	}
	return -1
}

// startReconnect retries the control connection in the background. The
// main loop keeps running meanwhile: it draws the last frame with a
// "reconnecting…" pill and handles keys, so C-b d still detaches. Panes
// resume their data streams on their own once control is back.
func (a *App) startReconnect() {
	if a.reconnecting > 0 {
		return
	}
	logf("connection lost: %v; reconnecting", a.api.Err())
	a.reconnecting = 1
	a.needDraw = true
	ctx, cancel := context.WithCancel(a.ctx)
	a.stopRetry = cancel
	// TRex may move to another host meanwhile, so hold on to the client
	// that dropped, and do nothing once it isn't TRex's any more.
	api := a.api
	post := func(fn func()) bool {
		select {
		case a.calls <- func() {
			if a.api == api {
				fn()
			}
		}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	go func() {
		defer cancel()
		for i := range reconnectAttempts {
			if i > 0 && !post(func() { a.reconnecting = i + 1; a.needDraw = true }) {
				return
			}
			err := api.Reconnect(ctx)
			if err == nil {
				select {
				case a.calls <- func() {
					if a.api != api {
						go api.Close()
						return
					}
					a.reconnected()
				}:
				case <-ctx.Done():
					api.Close()
				}
				return
			}
			logf("reconnect attempt %d: %v", i+1, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(reconnectDelay(i)):
			}
		}
		post(func() { a.leave("[lost server]") })
	}()
}

// reconnectAttempts and reconnectDelay give up after about 90 s.
const reconnectAttempts = 30

func reconnectDelay(i int) time.Duration {
	return time.Duration(200*(i+1)) * time.Millisecond
}

// reconnected runs on the main loop once the control connection is back:
// it attaches to the session again and picks up where it left off.
func (a *App) reconnected() {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	// The server may have given TRex a new client, attached to nothing.
	a.attachedAll = false
	err := a.attach(ctx, a.sessionID)
	a.reconnecting = 0
	a.needDraw = true
	if err != nil {
		if a.connLost() {
			return // dropped again; the main loop starts over
		}
		a.leave("[lost session: " + err.Error() + "]")
		return
	}
	a.loadKeymap()
	a.sizes = map[string][2]int{}
	a.syncPanes()
	a.showMessage("Reconnected")
}

// connLost says whether the control connection is down.
func (a *App) connLost() bool {
	select {
	case <-a.api.Done():
		return true
	default:
		return false
	}
}

// leave ends the client with a message to print.
func (a *App) leave(msg string) {
	a.exitMsg = msg
	select {
	case a.quit <- nil:
	default:
	}
}

func (a *App) shutdown() {
	for _, p := range a.panes {
		p.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	a.api.Call(ctx, "session.detach", a.sess(), nil)
}

// switchSession detaches from this session and attaches to another.
func (a *App) switchSession(id string) {
	logf("switch session %s -> %s", a.sessionID, id)
	if id == a.sessionID {
		return
	}
	old := a.sessionID
	a.resetSession()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.api.Call(ctx, "session.detach", map[string]any{"session_id": old}, nil)
	if err := a.attach(ctx, id); err != nil {
		a.showError("attach", err)
		a.attachBack(ctx, old)
		return
	}
	a.syncPanes()
	a.renderer.Invalidate()
	a.needDraw = true
}

// attachBack returns to the session TRex was on after a switch failed. If
// the connection is down, reconnecting attaches to it again instead.
func (a *App) attachBack(ctx context.Context, old string) {
	if err := a.attach(ctx, old); err != nil {
		if !a.connLost() {
			a.leave("[detached]")
		}
		return
	}
	a.syncPanes()
	a.renderer.Invalidate()
	a.needDraw = true
}

// resetSession drops what TRex keeps about the attached session before it
// attaches to another.
func (a *App) resetSession() {
	for bid, p := range a.panes {
		go p.Close()
		delete(a.panes, bid)
	}
	a.sizes = map[string][2]int{}
	a.tried = map[string]bool{}
	a.bells = map[string]bool{}
	a.themeSent = map[string]bool{}
	a.exitCopy()
	if sw, ok := a.overlay.(*switcher); ok {
		sw.close(a)
	}
	a.overlay = nil
	a.lastWindow, a.curWindow = "", ""
}

// switchHost attaches to a session on another Rex server: it connects
// there, then moves TRex's control connection, and with it every pane's
// data connection, to that server.
func (a *App) switchHost(key, sessionID, windowID string) {
	if key == a.hostKey {
		a.switchSession(sessionID)
		if windowID != "" && a.view != nil && windowID != a.view.ActiveWindowID {
			a.call("session.focus_window", a.sess("window_id", windowID), nil)
		}
		return
	}
	if a.hosts == nil {
		return
	}
	h, ok := a.hosts.Get(key)
	if !ok {
		a.showErrorText("That host is gone from the host list")
		return
	}
	name := hostName(h)
	a.showMessage("Connecting to " + name + "…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var c *rexapi.Client
		var err error
		if h.Local {
			c, err = rexapi.Dial(ctx, a.opts.Local, a.opts.Info)
		} else {
			c, _, err = rexapi.DialEndpoints(ctx, preferEndpoint(h.Endpoint, h.Def.Endpoints), a.opts.Info)
		}
		a.post(func() {
			if err != nil {
				a.showErrorText("Can't reach " + name + ": " + err.Error())
				return
			}
			a.moveTo(c, h, sessionID, windowID)
		})
	}()
}

// preferEndpoint puts the endpoint that answered last first.
func preferEndpoint(first string, eps []string) []string {
	if first == "" {
		return eps
	}
	out := []string{first}
	for _, e := range eps {
		if e != first {
			out = append(out, e)
		}
	}
	return out
}

func hostName(h hosts.Host) string {
	if h.Local {
		return "the local server"
	}
	return h.Label
}

// moveTo makes c TRex's connection and attaches to sessionID there. If the
// attach fails, TRex stays where it was.
func (a *App) moveTo(c *rexapi.Client, h hosts.Host, sessionID, windowID string) {
	logf("move to host %q session %s", h.Label, sessionID)
	old, oldHostID, oldSession := a.api, a.hostID, a.sessionID
	a.resetSession()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	old.Call(ctx, "session.detach", map[string]any{"session_id": oldSession}, nil)
	a.api, a.hostID = c, ""
	if err := a.attach(ctx, sessionID); err != nil {
		c.Close()
		a.api, a.hostID = old, oldHostID
		a.showError("attach", err)
		a.attachBack(ctx, oldSession)
		return
	}
	if a.stopRetry != nil {
		a.stopRetry()
	}
	a.reconnecting = 0
	old.Close()
	a.hostKey = h.ID
	a.hostLabel = ""
	if !h.Local {
		a.hostLabel = h.Label
	}
	a.attachedAll = false
	a.kmHash = ""
	a.blocks = map[string]*blockInfo{}
	a.procNames = map[string]string{}
	a.procAsked = map[string]time.Time{}
	a.loadKeymap()
	a.syncPanes()
	if windowID != "" && windowID != a.view.ActiveWindowID {
		a.call("session.focus_window", a.sess("window_id", windowID), nil)
	}
	a.renderer.Invalidate()
	a.needDraw = true
	if a.hostLabel != "" {
		a.showMessage("On " + a.hostLabel)
	}
}

// sessionTitle is the session's name, after its host's label when the
// session isn't on the local server.
func (a *App) sessionTitle() string {
	label := ""
	if a.view != nil {
		label = a.view.Label
	}
	if a.hostLabel != "" {
		return a.hostLabel + ":" + label
	}
	return label
}

// sessions lists the server's sessions in order.
func (a *App) sessions() []rexapi.SessionInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var list struct {
		Sessions []rexapi.SessionInfo `json:"sessions"`
	}
	if err := a.api.Call(ctx, "session.list", nil, &list); err != nil {
		a.showError("session.list", err)
	}
	return list.Sessions
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var _ = fmt.Sprintf
