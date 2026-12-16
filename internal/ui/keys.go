package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"trex/internal/actions"
	"trex/internal/input"
	"trex/internal/rexapi"
)

func (a *App) handleInput(evs []input.Event) {
	for _, ev := range evs {
		switch e := ev.(type) {
		case *input.Key:
			a.handleKey(*e)
		case *input.Mouse:
			a.handleMouse(*e)
		case *input.Paste:
			a.handlePaste(e.Text)
		case *input.OSC:
			a.handleOSC(e.Text)
		case *input.Focus:
			if b := a.focusedBlock(); b != "" {
				action := "out"
				if e.In {
					action = "in"
				}
				a.call("block.event", a.sess("block_id", b, "event", map[string]any{"type": "focus", "payload": map[string]any{"action": action}}), func(json.RawMessage, error) {})
			}
		}
	}
	a.needDraw = true
}

func (a *App) handlePaste(text string) {
	if pr, ok := a.overlay.(*prompt); ok {
		pr.insert(text)
		return
	}
	if a.overlay != nil || a.copy != nil {
		return
	}
	a.pasteText(text)
}

func (a *App) pasteText(text string) {
	b := a.focusedBlock()
	if b == "" || text == "" {
		return
	}
	a.call("block.event", a.sess("block_id", b, "event", map[string]any{"type": "paste", "payload": map[string]any{"text": text}}), nil)
	a.syncPaste(text)
}

func (a *App) handleKey(k input.Key) {
	// A key sequence in progress takes the key first. A key that starts
	// one (the prefix) also goes to the bindings over choosers and copy
	// mode, as in tmux; only text prompts keep it, for editing.
	startsSeq := false
	if len(a.prefix) == 0 {
		if res, _, _, _ := a.km.Lookup(a.mode, nil, k); res == actions.Partial {
			_, isPrompt := a.overlay.(*prompt)
			startsSeq = !isPrompt && !navKey(a.overlay, k)
		}
	}
	if a.overlay != nil && len(a.prefix) == 0 && !startsSeq {
		if a.overlay.key(a, k) {
			return
		}
	}
	if a.copy != nil && len(a.prefix) == 0 && !startsSeq {
		if a.copy.key(a, k) {
			return
		}
	}
	res, bd, raw, matched := a.km.Lookup(a.mode, a.prefix, k)
	switch res {
	case actions.Partial:
		if len(a.prefix) == 0 {
			a.prefixAt = time.Now()
			time.AfterFunc(hintDelay+10*time.Millisecond, a.markDirty)
		}
		a.prefix = append(a.prefix, matched)
		a.prefixRaw = append(a.prefixRaw, raw.Keys[len(a.prefixRaw)])
		return
	case actions.Run:
		prefixRaw := a.prefixRaw
		a.prefix, a.prefixRaw = nil, nil
		if bd.Action == "client.key.forward" {
			a.sendKey(k, prefixRaw)
			return
		}
		a.run(bd.Action, bd.Args, k)
		return
	case actions.Ignore:
		a.prefix, a.prefixRaw = nil, nil
		return
	}
	if len(a.prefix) > 0 {
		// tmux drops a key that isn't bound after the prefix.
		a.prefix, a.prefixRaw = nil, nil
		return
	}
	if a.overlay != nil || a.copy != nil {
		return
	}
	if a.exitKey(k) {
		return
	}
	a.sendKey(k, nil)
}

func (a *App) sendKey(k input.Key, prefix []string) {
	b := a.focusedBlock()
	if b == "" {
		return
	}
	p := a.sess("block_id", b, "key", k.Payload())
	if len(prefix) > 0 {
		p["prefix"] = prefix
	}
	// Keys go out in order; the server runs client.key calls one at a time.
	a.call("client.key", p, nil)
	// Typing returns a scrolled pane to the bottom, as a terminal does.
	if pn := a.panes[b]; pn != nil {
		pn.ScrollBottom()
	}
	// A key forwarded after a prefix stays in the focused pane: the
	// others would need the prefix keys encoded too.
	if len(prefix) == 0 {
		a.syncKey(k)
	}
}

type argMap map[string]any

func (m argMap) str(k string) string {
	s, _ := m[k].(string)
	return s
}

func (m argMap) num(k string, def int) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return def
}

func (m argMap) boolean(k string, def bool) bool {
	if v, ok := m[k].(bool); ok {
		return v
	}
	return def
}

// run performs an action by name.
func (a *App) run(name string, rawArgs json.RawMessage, k input.Key) {
	logf("run %s %s", name, rawArgs)
	var args argMap
	if len(rawArgs) > 0 {
		json.Unmarshal(rawArgs, &args)
	}
	if args == nil {
		args = argMap{}
	}
	focused := a.focusedBlock()
	win := a.activeWindow()
	switch name {
	case "pane.split":
		dir := args.str("direction")
		if dir == "" {
			dir = "right"
		}
		d, side := "horizontal", "after"
		switch dir {
		case "left":
			side = "before"
		case "up":
			d, side = "vertical", "before"
		case "down":
			d = "vertical"
		}
		p := a.sess("direction", d, "side", side, "layout", rexapi.ShellLayoutAt(a.newShellCwd(args.str("cwd"))), "focus", true)
		if focused != "" {
			p["anchor_id"] = focused
		}
		a.call("session.new_split", p, nil)
	case "pane.close":
		if focused == "" {
			return
		}
		if args.boolean("confirm", true) {
			a.confirm(fmt.Sprintf("kill-pane %d? (y/n)", a.paneIndex(focused)), func() { a.closeBlock(focused) })
			return
		}
		a.closeBlock(focused)
	case "pane.focus":
		a.call("session.focus_direction", a.sess("direction", args.str("direction")), nil)
	case "pane.focus_next":
		a.call("session.focus_next_pane", a.sess("wrap", true), nil)
	case "pane.focus_previous":
		a.call("session.focus_previous_pane", a.sess("wrap", true), nil)
	case "pane.focus_last":
		p := map[string]any{"session_id": a.sessionID}
		if win != nil {
			p["window_id"] = win.WindowID
		}
		a.call("focus_history.reverse", p, nil)
	case "pane.zoom":
		a.call("session.zoom_block", a.sess(), nil)
	case "pane.resize":
		a.resizePane(args.str("direction"), args.num("amount", 1))
	case "pane.swap":
		a.swapPane(args.str("direction") != "previous")
	case "pane.next_attention":
		a.nextAttention()
	case "client.layout":
		a.setLayout(args.str("name"))
	case "pane.break":
		a.breakPane(a.newShellCwd(args.str("cwd")))
	case "pane.join":
		a.joinPane(args.num("index", -1), args.str("direction"))
	case "pane.float":
		if focused != "" {
			a.call("session.float_block", a.sess("block_id", focused, "bounds", []float64{0.1, 0.1, 0.8, 0.8}), nil)
		}
	case "pane.popup":
		a.togglePopup()
	case "pane.edit_scrollback":
		a.editScrollback()
	case "pane.respawn":
		a.respawnPane(focused, args.boolean("kill", false))
	case "pane.rename":
		cur := ""
		if win != nil {
			if b := win.Block(focused); b != nil {
				cur = b.Label
			}
		}
		a.openPrompt("(rename-pane) ", cur, func(s string) {
			a.call("session.set_block_label", a.sess("block_id", focused, "label", s), nil)
		})
	case "pane.display":
		a.overlay = newDisplayPanes(a)
	case "pane.send_prefix":
		a.sendKey(input.CtrlKey('b', 0), nil)
	case "window.new":
		a.call("session.new_window", a.sess("layout", rexapi.ShellLayoutAt(a.newShellCwd(args.str("cwd")))), nil)
	case "window.next":
		a.call("session.focus_next_window", a.sess("wrap", true), nil)
	case "window.previous":
		a.call("session.focus_previous_window", a.sess("wrap", true), nil)
	case "window.last":
		if a.lastWindow != "" && a.view.Window(a.lastWindow) != nil {
			a.call("session.focus_window", a.sess("window_id", a.lastWindow), nil)
		} else {
			a.showErrorText("No last window")
		}
	case "window.select":
		i := args.num("index", 0)
		if i >= 0 && i < len(a.view.Windows) {
			a.call("session.focus_window", a.sess("window_id", a.view.Windows[i].WindowID), nil)
		} else {
			a.showErrorText(fmt.Sprintf("Window not found: %d", i))
		}
	case "window.close":
		if win == nil {
			return
		}
		id := win.WindowID
		do := func() { a.call("session.close_window", a.sess("window_id", id, "undoable", true), nil) }
		if args.boolean("confirm", true) {
			a.confirm(fmt.Sprintf("kill-window %s? (y/n)", win.Label), do)
			return
		}
		do()
	case "window.move":
		if win == nil {
			return
		}
		i := a.windowIndex(win.WindowID)
		n := len(a.view.Windows)
		switch args.str("direction") {
		case "left":
			a.moveWindow(win.WindowID, (i-1+n)%n)
		case "right":
			a.moveWindow(win.WindowID, (i+1)%n)
		default:
			a.showErrorText("window.move: direction is left or right")
		}
	case "window.rename":
		if win == nil {
			return
		}
		id := win.WindowID
		cur := win.Label
		if defaultLabel.MatchString(cur) {
			cur = ""
		}
		a.openPrompt("(rename-window) ", cur, func(s string) {
			a.call("session.set_window_label", a.sess("window_id", id, "label", s), nil)
		})
	case "window.sync":
		a.setSync(args.str("state"))
	case "window.choose":
		a.openSwitcher(true)
	case "session.choose":
		a.openSwitcher(false)
	case "session.rename":
		a.openPrompt("(rename-session) ", a.view.Label, func(s string) {
			a.call("session.set_label", a.sess("label", s), nil)
		})
	case "session.new":
		a.newSession(args.str("name"))
	case "session.next", "session.previous":
		ss := a.sessions()
		for i, s := range ss {
			if s.SessionID == a.sessionID && len(ss) > 1 {
				j := i + 1
				if name == "session.previous" {
					j = i - 1 + len(ss)
				}
				a.switchSession(ss[j%len(ss)].SessionID)
				return
			}
		}
	case "client.detach":
		a.leave(fmt.Sprintf("[detached (from session %s)]", a.sessionTitle()))
	case "client.command_prompt":
		a.openPrompt(":", "", a.runCommand)
	case "client.palette":
		a.openPalette()
	case "client.copy_mode":
		a.enterCopy()
		if k.Name == "pageup" && a.copy != nil {
			a.copy.page(a, -1)
		}
	case "client.hints":
		a.enterHints()
	case "client.paste":
		a.pasteText(a.paste)
	case "client.search_all":
		all := a.searchAllSessions
		switch args.str("scope") {
		case "all":
			all = true
		case "session":
			all = false
		}
		a.openSearchAll(args.str("query"), all)
	case "client.list_keys":
		a.overlay = newKeyList(a)
	case "client.undo_close":
		a.call("client.undo_close", nil, func(raw json.RawMessage, err error) {
			if err != nil {
				a.showError("undo", err)
			}
		})
	case "client.refresh":
		a.renderer.Invalidate()
	case "client.mode.enter":
		m := args.str("name")
		if !a.km.HasMode(m) {
			a.showErrorText("No mode named " + m)
			return
		}
		a.mode = m
	case "client.mode.exit", "client.mode.exit_all":
		a.mode = ""
	default:
		a.serverAction(name, rawArgs)
	}
}

// serverAction runs an action from the config file or a block.
func (a *App) serverAction(name string, rawArgs json.RawMessage) {
	p := map[string]any{"action": name, "origin": "key", "session_id": a.sessionID}
	if len(rawArgs) > 0 && string(rawArgs) != "null" {
		p["args"] = rawArgs
	}
	if b := a.focusedBlock(); b != "" && strings.Contains(name, ".") {
		p["block_id"] = b
	}
	a.call("client.action", p, func(raw json.RawMessage, err error) {
		if err != nil {
			a.showError(name, err)
			return
		}
		var res struct {
			ClientActions []struct {
				Action string          `json:"action"`
				Args   json.RawMessage `json:"args"`
			} `json:"client_actions"`
		}
		json.Unmarshal(raw, &res)
		for _, ca := range res.ClientActions {
			if actions.Find(ca.Action) != nil {
				a.run(ca.Action, ca.Args, input.Key{})
			}
		}
	})
}

func (a *App) closeBlock(id string) {
	a.call("block.close", a.sess("block_id", id, "undoable", true), nil)
}

// paneIndex is the pane's number in layout order, as display-panes shows.
func (a *App) paneIndex(id string) int {
	if a.lastLay != nil {
		for i, p := range a.lastLay.Panes {
			if p.BlockID == id {
				return i
			}
		}
	}
	return 0
}

// resizePane moves the border of the nearest split in the direction's axis.
func (a *App) resizePane(dir string, amount int) {
	win := a.activeWindow()
	focused := a.focusedBlock()
	if win == nil || focused == "" || len(win.Layers) == 0 || win.Layers[0].Layout == nil {
		return
	}
	want := "horizontal"
	if dir == "up" || dir == "down" {
		want = "vertical"
	}
	sign := 1.0
	if dir == "left" || dir == "up" {
		sign = -1
	}
	// Walk from the root to the focused block, remembering the deepest
	// split on the right axis.
	var found *rexapi.Node
	var inBefore bool
	n := win.Layers[0].Layout
	for n != nil && n.Split != nil {
		s := n.Split
		before := contains(s.Before, focused)
		if s.Direction == want {
			found, inBefore = n, before
		}
		if before {
			n = s.Before
		} else {
			n = s.After
		}
	}
	if found == nil {
		return
	}
	_ = inBefore
	area := a.area()
	cells := float64(area.W) * found.Rect[2]
	if want == "vertical" {
		cells = float64(area.H) * found.Rect[3]
	}
	if cells < 2 {
		return
	}
	ratio := found.Split.Ratio + sign*float64(amount)/cells
	if ratio < 0.02 {
		ratio = 0.02
	}
	if ratio > 0.98 {
		ratio = 0.98
	}
	before := anyLeaf(found.Split.Before)
	after := anyLeaf(found.Split.After)
	// Update our copy at once so held keys add up before the view returns.
	found.Split.Ratio = ratio
	a.call("session.resize_pane", a.sess("direction", want, "before_block_id", before, "after_block_id", after, "ratio", ratio), nil)
}

func contains(n *rexapi.Node, id string) bool {
	found := false
	n.Leaves(func(l *rexapi.Node) {
		if l.BlockID == id {
			found = true
		}
	})
	return found
}

func anyLeaf(n *rexapi.Node) string {
	id := ""
	n.Leaves(func(l *rexapi.Node) {
		if id == "" {
			id = l.BlockID
		}
	})
	return id
}

func (a *App) swapPane(next bool) {
	win := a.activeWindow()
	focused := a.focusedBlock()
	if win == nil || len(win.Layers) == 0 {
		return
	}
	var ids []string
	win.Layers[0].Layout.Leaves(func(n *rexapi.Node) { ids = append(ids, n.BlockID) })
	if len(ids) < 2 {
		return
	}
	for i, id := range ids {
		if id == focused {
			j := i + 1
			if !next {
				j = i - 1 + len(ids)
			}
			other := ids[j%len(ids)]
			a.call("session.swap_blocks", a.sess("block_id", focused, "other_block_id", other), nil)
			return
		}
	}
}

func (a *App) newSession(name string) { a.newSessionIn(name, "") }

// newSessionIn makes a session whose shell starts in dir, and attaches.
func (a *App) newSessionIn(name, dir string) {
	p := map[string]any{"initial_windows": []any{map[string]any{"layout": rexapi.ShellLayoutAt(dir)}}}
	if name != "" {
		p["label"] = name
	}
	a.call("session.create", p, func(raw json.RawMessage, err error) {
		if err != nil {
			a.showError("new-session", err)
			return
		}
		var r struct {
			SessionID string `json:"session_id"`
		}
		json.Unmarshal(raw, &r)
		a.switchSession(r.SessionID)
	})
}

// newSessionOnLabel makes a session on the host with this label (the
// local server for "local") and attaches to it.
func (a *App) newSessionOnLabel(label, name string) {
	if a.hosts == nil {
		a.showErrorText("No host list")
		return
	}
	if strings.EqualFold(label, "local") {
		label = ""
	}
	h, ok := a.hosts.Find(label)
	if !ok {
		a.showErrorText("No host called " + label)
		return
	}
	a.newSessionOn(h.ID, name)
}

// newSessionOn makes a session on the host with this key, then attaches.
func (a *App) newSessionOn(key, name string) {
	if key == a.hostKey {
		a.newSession(name)
		return
	}
	h, ok := a.hosts.Get(key)
	if !ok || h.Client == nil {
		a.showErrorText("Can't reach " + hostName(h) + " to make a session there")
		return
	}
	p := map[string]any{"initial_windows": []any{map[string]any{"layout": rexapi.ShellLayout()}}}
	if name != "" {
		p["label"] = name
	}
	go func() {
		var r struct {
			SessionID string `json:"session_id"`
		}
		err := h.Client.Call(bg(), "session.create", p, &r)
		a.post(func() {
			if err != nil {
				a.showError("new-session", err)
				return
			}
			a.switchHost(key, r.SessionID, "")
		})
	}()
}

// breakPane moves the focused pane into a new window, as tmux's
// break-pane. Rex can't make a window from a running block, so TRex makes
// a window with a placeholder shell, started in cwd, moves the pane beside
// it and closes the placeholder.
func (a *App) breakPane(cwd string) {
	win := a.activeWindow()
	focused := a.focusedBlock()
	if win == nil || focused == "" {
		return
	}
	n := 0
	for _, l := range win.Layers {
		n += len(l.Blocks)
	}
	if n < 2 {
		a.showErrorText("can't break with only one pane")
		return
	}
	a.call("session.new_window", a.sess("layout", rexapi.ShellLayoutAt(cwd), "focus", false), func(raw json.RawMessage, err error) {
		if err != nil {
			a.showError("break-pane", err)
			return
		}
		var r struct {
			BlockIDs []string `json:"block_ids"`
		}
		json.Unmarshal(raw, &r)
		if len(r.BlockIDs) != 1 {
			return
		}
		placeholder := r.BlockIDs[0]
		a.call("session.move_block", a.sess("block_id", focused, "anchor_block_id", placeholder), func(_ json.RawMessage, err error) {
			if err != nil {
				a.showError("break-pane", err)
			}
			a.call("block.close", a.sess("block_id", placeholder), nil)
		})
	})
}

// newShellCwd is the directory a new shell starts in, for an action's cwd
// arg: the focused pane's directory for "pane" or no arg, or "" (the home
// directory) for "home". It is "" too when the pane's directory is
// unknown, or the pane runs on another host than the server, where its
// directory means nothing.
func (a *App) newShellCwd(mode string) string {
	if mode == "home" {
		return ""
	}
	return a.paneCwd(a.focusedBlock())
}

// joinPane moves the focused pane beside the focused pane of window index.
func (a *App) joinPane(index int, dir string) {
	focused := a.focusedBlock()
	if index < 0 || index >= len(a.view.Windows) || focused == "" {
		a.showErrorText("join-pane: no such window")
		return
	}
	target := a.view.Windows[index]
	if target.WindowID == a.view.ActiveWindowID || target.FocusedBlockID == "" {
		a.showErrorText("join-pane: pick another window")
		return
	}
	d, side := "vertical", "after"
	switch dir {
	case "right":
		d = "horizontal"
	case "left":
		d, side = "horizontal", "before"
	case "up":
		side = "before"
	}
	a.call("session.move_block", a.sess("block_id", focused, "anchor_block_id", target.FocusedBlockID, "direction", d, "side", side), nil)
}

// navKey reports whether k is one of the ctrl-letter motions a filtered
// list (the palette, the switcher) takes for itself, so a binding that
// starts a sequence on it, such as one of your own on ctrl-j, doesn't
// swallow it.
func navKey(o overlay, k input.Key) bool {
	switch o.(type) {
	case *palette, *switcher:
	default:
		return false
	}
	if k.Mods != input.Ctrl {
		return false
	}
	switch k.Unshifted {
	case 'j', 'k', 'n', 'p', 'h', 'l':
		return true
	}
	return false
}
