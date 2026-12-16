package ui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"trex/internal/actions"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/screen"
)

// overlay is a prompt, chooser or other mode drawn over the session.
type overlay interface {
	// key handles a key; false lets it go on to the key bindings.
	key(a *App, k input.Key) bool
	// fullscreen overlays replace the window area.
	fullscreen() bool
	draw(a *App, g *screen.Grid, area layout.Rect)
}

// prompt is a one-line editor in the status line.
type prompt struct {
	label  string
	text   []rune
	pos    int
	done   func(string)
	cancel func() // called when the prompt is closed without an answer
	callID string // set for a prompt a Lua action asked for
	single bool   // a y/n question: any key answers
	hist   *[]string
	hi     int
	onTab  func() // what tab does, if not completing a command
}

var commandHistory []string

func (a *App) openPrompt(label, initial string, done func(string)) {
	p := &prompt{label: label, text: []rune(initial), done: done}
	p.pos = len(p.text)
	if label == ":" {
		p.hist = &commandHistory
		p.hi = len(commandHistory)
	}
	a.overlay = p
}

func (a *App) confirm(question string, yes func()) {
	a.overlay = &prompt{label: question + " ", single: true, done: func(s string) {
		if s == "y" || s == "Y" {
			yes()
		}
	}}
}

func (p *prompt) fullscreen() bool                              { return false }
func (p *prompt) draw(a *App, g *screen.Grid, area layout.Rect) {}

func (p *prompt) insert(s string) {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	p.text = append(p.text[:p.pos], append(r, p.text[p.pos:]...)...)
	p.pos += len(r)
}

func (p *prompt) key(a *App, k input.Key) bool {
	if p.single {
		a.overlay = nil
		p.done(k.Text)
		return true
	}
	ctrl := k.Mods&input.Ctrl != 0
	switch {
	case k.Name == "esc" || ctrl && k.Unshifted == 'c' || ctrl && k.Unshifted == 'g':
		a.overlay = nil
		if p.cancel != nil {
			p.cancel()
		}
	case k.Name == "enter":
		a.overlay = nil
		s := string(p.text)
		if p.hist != nil && strings.TrimSpace(s) != "" {
			*p.hist = append(*p.hist, s)
		}
		p.done(s)
	case k.Name == "backspace" || ctrl && k.Unshifted == 'h':
		if p.pos > 0 {
			p.text = append(p.text[:p.pos-1], p.text[p.pos:]...)
			p.pos--
		} else if len(p.text) == 0 && p.callID == "" {
			a.overlay = nil
			if p.cancel != nil {
				p.cancel()
			}
		}
	case k.Name == "delete" || ctrl && k.Unshifted == 'd':
		if p.pos < len(p.text) {
			p.text = append(p.text[:p.pos], p.text[p.pos+1:]...)
		}
	case k.Name == "left" || ctrl && k.Unshifted == 'b':
		if p.pos > 0 {
			p.pos--
		}
	case k.Name == "right" || ctrl && k.Unshifted == 'f':
		if p.pos < len(p.text) {
			p.pos++
		}
	case k.Name == "home" || ctrl && k.Unshifted == 'a':
		p.pos = 0
	case k.Name == "end" || ctrl && k.Unshifted == 'e':
		p.pos = len(p.text)
	case ctrl && k.Unshifted == 'u':
		p.text = p.text[p.pos:]
		p.pos = 0
	case ctrl && k.Unshifted == 'k':
		p.text = p.text[:p.pos]
	case ctrl && k.Unshifted == 'w':
		i := p.pos
		for i > 0 && p.text[i-1] == ' ' {
			i--
		}
		for i > 0 && p.text[i-1] != ' ' {
			i--
		}
		p.text = append(p.text[:i], p.text[p.pos:]...)
		p.pos = i
	case k.Name == "up" && p.hist != nil:
		if p.hi > 0 {
			p.hi--
			p.text = []rune((*p.hist)[p.hi])
			p.pos = len(p.text)
		}
	case k.Name == "down" && p.hist != nil:
		if p.hi < len(*p.hist)-1 {
			p.hi++
			p.text = []rune((*p.hist)[p.hi])
		} else {
			p.hi = len(*p.hist)
			p.text = nil
		}
		p.pos = len(p.text)
	case k.Name == "tab":
		if p.onTab != nil {
			p.onTab()
		} else if p.label == ":" {
			p.complete()
		}
	case k.Text != "" && k.Mods&(input.Ctrl|input.Alt|input.Super) == 0:
		p.insert(k.Text)
	}
	return true
}

func (p *prompt) complete() {
	s := string(p.text[:p.pos])
	if strings.Contains(s, " ") {
		return
	}
	var match []string
	for _, c := range commandNames() {
		if strings.HasPrefix(c, s) {
			match = append(match, c)
		}
	}
	if len(match) == 0 {
		return
	}
	common := match[0]
	for _, m := range match[1:] {
		for !strings.HasPrefix(m, common) {
			common = common[:len(common)-1]
		}
	}
	if len(match) == 1 {
		common += " "
	}
	rest := p.text[p.pos:]
	p.text = append([]rune(common), rest...)
	p.pos = utf8.RuneCountInString(common)
}

func (p *prompt) drawLine(g *screen.Grid, y int) screen.Cursor {
	if p.single {
		x := pill(g, 0, y, g.W, strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(p.label), "(y/n)")), pillYellow)
		g.Text(x+1, y, g.W, "y/n", stGrey)
		return screen.Cursor{}
	}
	label := strings.TrimSpace(p.label)
	x := 0
	if label != "" && label != ":" {
		x = pill(g, 0, y, g.W, strings.Trim(label, "()"), pillAccent) + 1
	}
	x = g.Text(x, y, g.W, "❯ ", stAccent)
	start := 0
	// Scroll so the cursor stays on screen.
	for x+screen.StringWidth(string(p.text[start:p.pos])) >= g.W && start < p.pos {
		start++
	}
	cx := x + screen.StringWidth(string(p.text[start:p.pos]))
	g.Text(x, y, g.W, string(p.text[start:]), stText)
	return screen.Cursor{Visible: true, X: cx, Y: y, Shape: 0}
}

// keyList shows the key bindings, as tmux's list-keys.
type keyList struct {
	lines []string
	top   int
}

func newKeyList(a *App) overlay {
	kl := &keyList{}
	for _, b := range a.km.Bindings() {
		keys := strings.Join(b.Keys, " ")
		if b.Mode != "" {
			keys = b.Mode + "/" + keys
		}
		args := ""
		if len(b.Args) > 0 {
			args = " " + string(b.Args)
		}
		kl.lines = append(kl.lines, fmt.Sprintf("%-24s %s%s  (%s)", keys, b.Action, args, b.Source))
	}
	return kl
}

func (k *keyList) fullscreen() bool { return true }

func (k *keyList) key(a *App, key input.Key) bool {
	switch {
	case key.Name == "esc" || key.Text == "q" || key.Name == "enter":
		a.overlay = nil
	case key.Name == "up" || key.Text == "k":
		k.top = max(0, k.top-1)
	case key.Name == "down" || key.Text == "j":
		k.top = min(max(0, len(k.lines)-1), k.top+1)
	case key.Name == "pageup" || key.Text == "b":
		k.top = max(0, k.top-a.area().H)
	case key.Name == "pagedown" || key.Text == " " || key.Name == "space":
		k.top = min(max(0, len(k.lines)-1), k.top+a.area().H)
	case key.Text == "g":
		k.top = 0
	case key.Text == "G":
		k.top = max(0, len(k.lines)-a.area().H)
	}
	return true
}

func (k *keyList) draw(a *App, g *screen.Grid, area layout.Rect) {
	for i := 0; i < area.H && k.top+i < len(k.lines); i++ {
		g.Text(area.X, area.Y+i, area.X+area.W, k.lines[k.top+i], screen.Style{})
	}
	pos := fmt.Sprintf("[%d/%d]", k.top, len(k.lines))
	g.Text(area.X+area.W-len(pos), area.Y, area.X+area.W, pos, styleCopyPos)
}

// displayPanes shows each pane's number; a digit focuses that pane.
type displayPanes struct {
	until time.Time
}

func newDisplayPanes(a *App) overlay {
	d := &displayPanes{until: time.Now().Add(time.Second)}
	time.AfterFunc(time.Second+10*time.Millisecond, func() {
		a.post(func() {
			if a.overlay == d {
				a.overlay = nil
				a.needDraw = true
			}
		})
	})
	return d
}

func (d *displayPanes) fullscreen() bool                              { return false }
func (d *displayPanes) draw(a *App, g *screen.Grid, area layout.Rect) {}

func (d *displayPanes) key(a *App, k input.Key) bool {
	a.overlay = nil
	if len(k.Text) == 1 && k.Text[0] >= '0' && k.Text[0] <= '9' && a.lastLay != nil {
		i := int(k.Text[0] - '0')
		if i < len(a.lastLay.Panes) {
			a.call("session.focus_block", a.sess("block_id", a.lastLay.Panes[i].BlockID), nil)
		}
		return true
	}
	return false
}

func (d *displayPanes) drawOver(a *App, g *screen.Grid, lw *layout.Window) {
	focused := a.focusedBlock()
	for i, p := range lw.Panes {
		st := stylePaneNum
		if p.BlockID == focused {
			st = stylePaneNumAct
		}
		label := " " + strconv.Itoa(i) + " "
		cols, rows := 0, 0
		if pn := a.panes[p.BlockID]; pn != nil {
			cols, rows = pn.Size()
		}
		size := fmt.Sprintf(" %dx%d ", cols, rows)
		x := p.Rect.X + max(0, (p.Rect.W-len(label))/2)
		y := p.Rect.Y + p.Rect.H/2
		bg := st
		bg.Attrs |= screen.Inverse
		g.Text(x, y, p.Rect.X+p.Rect.W, label, bg)
		g.Text(p.Rect.X+max(0, (p.Rect.W-len(size))/2), y+1, p.Rect.X+p.Rect.W, size, st)
	}
}

// commandNames lists the names the command prompt accepts.
func commandNames() []string {
	return []string{
		"break-pane", "display-popup", "edit-scrollback", "float-pane", "join-pane", "move-pane", "choose-session", "choose-tree", "choose-window", "command-palette", "command-prompt", "copy-mode",
		"detach-client", "display-message", "display-panes", "kill-pane", "kill-server", "kill-session",
		"kill-window", "last-pane", "last-window", "list-keys", "new-session", "new-window",
		"next-window", "paste-buffer", "previous-window", "refresh-client", "rename-session",
		"rename-window", "resize-pane", "select-layout", "select-pane", "select-window",
		"send-keys", "send-prefix", "set-buffer", "split-window", "swap-pane", "switch-client",
		"undo-close", "zoom", "layout", "next-attention", "sync", "set-window-option", "hints", "search-all",
	}
}

var commandAliases = map[string]string{
	"splitw": "split-window", "neww": "new-window", "killp": "kill-pane", "killw": "kill-window",
	"selectp": "select-pane", "selectw": "select-window", "resizep": "resize-pane",
	"renamew": "rename-window", "rename": "rename-session", "detach": "detach-client",
	"next": "next-window", "prev": "previous-window", "last": "last-window", "lastp": "last-pane",
	"swapp": "swap-pane", "respawnp": "respawn-pane", "breakp": "break-pane", "joinp": "join-pane", "movep": "move-pane", "switchc": "switch-client", "new": "new-session",
	"lsk": "list-keys", "displayp": "display-panes", "pasteb": "paste-buffer", "copy": "copy-mode",
	"display": "display-message", "send": "send-keys", "setb": "set-buffer", "setw": "set-window-option",
	"set-option": "set", "movew": "move-window", "swapw": "swap-window",
}

// runCommand runs a tmux-style command line.
func (a *App) runCommand(line string) {
	for _, part := range strings.Split(line, ";") {
		a.runOne(strings.TrimSpace(part))
	}
}

func (a *App) runOne(line string) {
	words := splitWords(line)
	if len(words) == 0 {
		return
	}
	cmd := words[0]
	if c, ok := commandAliases[cmd]; ok {
		cmd = c
	}
	flags := map[string]string{}
	var rest []string
	for i := 1; i < len(words); i++ {
		w := words[i]
		if strings.HasPrefix(w, "-") && len(w) == 2 {
			f := w[1:]
			// Flags that take a value.
			if strings.Contains("tsnTFH", f) && i+1 < len(words) {
				flags[f] = words[i+1]
				i++
			} else {
				flags[f] = ""
			}
			continue
		}
		rest = append(rest, w)
	}
	has := func(f string) bool { _, ok := flags[f]; return ok }
	arg := strings.Join(rest, " ")
	run := func(name string, args map[string]any) {
		var raw json.RawMessage
		if args != nil {
			raw, _ = json.Marshal(args)
		}
		a.run(name, raw, input.Key{})
	}
	dirFlag := func() string {
		switch {
		case has("L"):
			return "left"
		case has("R"):
			return "right"
		case has("U"):
			return "up"
		case has("D"):
			return "down"
		}
		return ""
	}
	switch cmd {
	case "split-window":
		dir := "down"
		if has("h") {
			dir = "right"
		}
		if has("b") {
			dir = map[string]string{"down": "up", "right": "left"}[dir]
		}
		run("pane.split", map[string]any{"direction": dir})
	case "new-window":
		run("window.new", nil)
	case "kill-pane":
		run("pane.close", map[string]any{"confirm": false})
	case "kill-window":
		run("window.close", map[string]any{"confirm": false})
	case "kill-session":
		a.call("session.destroy", a.sess("undoable", true), nil)
	case "select-pane":
		if d := dirFlag(); d != "" {
			run("pane.focus", map[string]any{"direction": d})
		} else if t, ok := flags["T"]; ok {
			a.call("session.set_block_label", a.sess("block_id", a.focusedBlock(), "label", t), nil)
		} else if has("l") {
			run("pane.focus_last", nil)
		} else if t, ok := flags["t"]; ok {
			if i, err := strconv.Atoi(t); err == nil && a.lastLay != nil && i < len(a.lastLay.Panes) {
				a.call("session.focus_block", a.sess("block_id", a.lastLay.Panes[i].BlockID), nil)
			}
		}
	case "last-pane":
		run("pane.focus_last", nil)
	case "resize-pane":
		if has("Z") {
			run("pane.zoom", nil)
			return
		}
		n := 1
		if v, err := strconv.Atoi(arg); err == nil {
			n = v
		}
		if d := dirFlag(); d != "" {
			run("pane.resize", map[string]any{"direction": d, "amount": n})
		}
	case "zoom":
		run("pane.zoom", nil)
	case "swap-pane":
		dir := "next"
		if has("U") {
			dir = "previous"
		}
		run("pane.swap", map[string]any{"direction": dir})
	case "break-pane":
		run("pane.break", nil)
	case "float-pane":
		run("pane.float", nil)
	case "display-popup", "popup":
		run("pane.popup", nil)
	case "edit-scrollback":
		run("pane.edit_scrollback", nil)
	case "respawn-pane":
		run("pane.respawn", map[string]any{"kill": has("k")})
	case "join-pane", "move-pane":
		t := strings.TrimPrefix(flags["t"], ":")
		i, err := strconv.Atoi(t)
		if err != nil {
			a.showErrorText("join-pane: give a window with -t, such as -t 1")
			return
		}
		dir := "down"
		if has("h") {
			dir = "right"
		}
		if has("b") {
			dir = map[string]string{"down": "up", "right": "left"}[dir]
		}
		run("pane.join", map[string]any{"index": i, "direction": dir})
	case "select-window":
		t := flags["t"]
		if t == "" {
			t = arg
		}
		if i, err := strconv.Atoi(strings.TrimPrefix(t, ":")); err == nil {
			run("window.select", map[string]any{"index": i})
		} else if has("l") {
			run("window.last", nil)
		} else if has("n") {
			run("window.next", nil)
		} else if has("p") {
			run("window.previous", nil)
		} else {
			for _, w := range a.view.Windows {
				if w.Label == t {
					a.call("session.focus_window", a.sess("window_id", w.WindowID), nil)
					return
				}
			}
			a.showErrorText("can't find window: " + t)
		}
	case "move-window", "swap-window":
		a.moveWindowCommand(cmd, flags["t"], arg, dirFlag())
	case "next-window":
		run("window.next", nil)
	case "previous-window":
		run("window.previous", nil)
	case "last-window":
		run("window.last", nil)
	case "rename-window":
		if arg == "" {
			run("window.rename", nil)
		} else if w := a.activeWindow(); w != nil {
			a.call("session.set_window_label", a.sess("window_id", w.WindowID, "label", arg), nil)
		}
	case "rename-session":
		if arg == "" {
			run("session.rename", nil)
		} else {
			a.call("session.set_label", a.sess("label", arg), nil)
		}
	case "new-session":
		if label := flags["H"]; label != "" {
			a.newSessionOnLabel(label, flags["s"])
		} else {
			a.newSession(flags["s"])
		}
	case "switch-client":
		switch {
		case has("n"):
			run("session.next", nil)
		case has("p"):
			run("session.previous", nil)
		case flags["t"] != "":
			for _, s := range a.sessions() {
				if s.Label == flags["t"] || s.SessionID == flags["t"] {
					a.switchSession(s.SessionID)
					return
				}
			}
			a.showErrorText("can't find session: " + flags["t"])
		}
	case "choose-session":
		run("session.choose", nil)
	case "choose-window", "choose-tree":
		run("window.choose", nil)
	case "detach-client":
		run("client.detach", nil)
	case "copy-mode":
		run("client.copy_mode", nil)
	case "hints":
		run("client.hints", nil)
	case "paste-buffer":
		run("client.paste", nil)
	case "set-buffer":
		a.paste = arg
	case "set":
		var name, value string
		if len(rest) > 0 {
			name = rest[0]
		}
		if len(rest) > 1 {
			value = rest[1]
		}
		a.setOption(name, value)
	case "list-keys":
		run("client.list_keys", nil)
	case "display-panes":
		run("pane.display", nil)
	case "display-message":
		a.showMessage(arg)
	case "send-prefix":
		run("pane.send_prefix", nil)
	case "send-keys":
		for _, w := range rest {
			a.sendKeysWord(w)
		}
	case "refresh-client":
		run("client.refresh", nil)
	case "next-attention":
		run("pane.next_attention", nil)
	case "sync", "synchronize-panes":
		a.runSync(arg)
	case "set-window-option":
		if len(rest) == 0 || rest[0] != "synchronize-panes" {
			a.showErrorText("set-window-option: only synchronize-panes is supported")
			return
		}
		a.runSync(strings.Join(rest[1:], " "))
	case "layout":
		var args map[string]any
		if arg != "" {
			args = map[string]any{"name": arg}
		}
		run("client.layout", args)
	case "undo-close":
		run("client.undo_close", nil)
	case "search-all":
		args := map[string]any{"scope": "session"}
		if has("a") {
			args["scope"] = "all"
		}
		if arg != "" {
			args["query"] = arg
		}
		run("client.search_all", args)
	case "command-prompt":
		run("client.command_prompt", nil)
	case "command-palette":
		run("client.palette", nil)
	case "kill-server":
		a.showMessage("kill-server: stop the Rex server with `rex server stop`")
	case "select-layout":
		a.showMessage("select-layout: Rex keeps the layout; resize or swap panes instead")
	default:
		// An action by name with JSON args: one of TRex's own, such as
		// client.mode.enter {"name":"resize"}, or a Rex action from the
		// config file or a block, such as com.superlogical.terminal.clear.
		if a.km.Available(cmd) {
			var raw json.RawMessage
			if arg != "" && json.Valid([]byte(arg)) {
				raw = json.RawMessage(arg)
			}
			if actions.Find(cmd) != nil {
				a.run(cmd, raw, input.Key{})
				return
			}
			a.serverAction(cmd, raw)
			return
		}
		a.showErrorText("unknown command: " + cmd)
	}
}

// sendKeysWord types a send-keys word: a key name such as Enter or C-c,
// or literal text.
func (a *App) sendKeysWord(w string) {
	names := map[string]string{"Enter": "enter", "Escape": "esc", "Tab": "tab", "BSpace": "backspace",
		"Up": "up", "Down": "down", "Left": "left", "Right": "right", "Space": "space"}
	codes := map[string]string{"enter": "enter", "esc": "escape", "tab": "tab", "backspace": "backspace",
		"up": "arrow_up", "down": "arrow_down", "left": "arrow_left", "right": "arrow_right"}
	if n, ok := names[w]; ok {
		if n == "space" {
			a.sendKey(input.CharKey(' ', 0), nil)
			return
		}
		a.sendKey(input.NamedKey(codes[n], n, 0), nil)
		return
	}
	if strings.HasPrefix(w, "C-") && utf8.RuneCountInString(w) == 3 {
		r, _ := utf8.DecodeRuneInString(w[2:])
		a.sendKey(input.CtrlKey(r, 0), nil)
		return
	}
	for _, r := range w {
		a.sendKey(input.CharKey(r, 0), nil)
	}
}

// splitWords splits a command line on spaces, keeping quoted words whole.
func splitWords(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	in := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			in = true
		case r == ' ' || r == '\t':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}
