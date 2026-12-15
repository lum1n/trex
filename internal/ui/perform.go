package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"trex/internal/actions"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/screen"
)

// reply answers a client_*_requested event.
func (a *App) reply(callID string, result any, errCode, errMsg string) {
	p := map[string]any{"call_id": callID}
	if errCode != "" {
		p["error"] = map[string]any{"code": errCode, "message": errMsg}
	} else {
		raw, _ := json.Marshal(result)
		p["result"] = json.RawMessage(raw)
	}
	a.call("client.reply", p, func(_ json.RawMessage, err error) {
		if err != nil {
			logf("client.reply %s: %v", callID, err)
		}
	})
}

// handleClientRequest handles events that ask this client to do something.
// It reports whether ev was one.
func (a *App) handleClientRequest(typ string, payload json.RawMessage) bool {
	switch typ {
	case "client_perform_requested":
		var r struct {
			CallID    string          `json:"call_id"`
			Action    string          `json:"action"`
			Args      json.RawMessage `json:"args"`
			SessionID string          `json:"session_id"`
			BlockID   string          `json:"block_id"`
		}
		json.Unmarshal(payload, &r)
		a.perform(r.CallID, r.Action, r.Args, r.SessionID, r.BlockID)
	case "client_prompt_requested":
		var r struct {
			CallID    string    `json:"call_id"`
			Action    string    `json:"action"`
			Prompt    luaPrompt `json:"prompt"`
			TimeoutMS int       `json:"timeout_ms"`
		}
		json.Unmarshal(payload, &r)
		a.showLuaPrompt(r.CallID, r.Action, r.Prompt, r.TimeoutMS)
	case "client_prompt_ended":
		var r struct {
			CallID string `json:"call_id"`
		}
		json.Unmarshal(payload, &r)
		a.closeLuaPrompt(r.CallID)
	case "client_call_requested":
		var r struct {
			CallID string `json:"call_id"`
		}
		json.Unmarshal(payload, &r)
		// TRex never offers other servers to client.action.
		a.reply(r.CallID, nil, "not_supported", "trex is connected to one server only")
	default:
		return false
	}
	return true
}

// perform runs one of TRex's actions for another client (client.perform).
func (a *App) perform(callID, action string, args json.RawMessage, sessionID, blockID string) {
	if actions.Find(action) == nil {
		a.reply(callID, nil, "not_supported", "trex has no action "+action)
		return
	}
	if sessionID != "" && sessionID != a.sessionID {
		a.reply(callID, nil, "refused", "trex is showing another session")
		return
	}
	if len(args) > 0 && string(args) != "null" {
		var m map[string]any
		if json.Unmarshal(args, &m) != nil {
			a.reply(callID, nil, "bad_request", "args must be an object")
			return
		}
	}
	logf("perform %s %s (block %s)", action, args, blockID)
	if blockID != "" && blockID != a.focusedBlock() {
		// Act on that block: focus it first. Focus changes run in order
		// with the action's own requests.
		a.call("session.focus_block", a.sess("block_id", blockID), nil)
		if w := a.view.Window(a.windowOf(blockID)); w != nil {
			w.FocusedBlockID = blockID
			a.view.ActiveWindowID = w.WindowID
		}
	}
	a.run(action, args, input.Key{})
	a.reply(callID, nil, "", "")
	a.needDraw = true
}

type luaPrompt struct {
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Placeholder string `json:"placeholder"`
	Value       string `json:"value"`
	Confirm     string `json:"confirm"`
	Multiple    bool   `json:"multiple"`
	AllowOther  bool   `json:"allow_other"`
	Items       []struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Subtitle string `json:"subtitle"`
		Detail   string `json:"detail"`
		Selected bool   `json:"selected"`
	} `json:"items"`
}

// showLuaPrompt shows a question that a Lua action asked with rex.ui.
func (a *App) showLuaPrompt(callID, action string, p luaPrompt, timeoutMS int) {
	title := p.Title
	if title == "" {
		title = action
	}
	answered := false
	answer := func(result any) {
		if answered {
			return
		}
		answered = true
		a.reply(callID, result, "", "")
	}
	cancel := func() { answer(map[string]any{"cancelled": true}) }
	switch p.Kind {
	case "input":
		pr := &prompt{label: title + ": ", text: []rune(p.Value), callID: callID, cancel: cancel,
			done: func(s string) { answer(map[string]any{"text": s}) }}
		pr.pos = len(pr.text)
		a.overlay = pr
	case "pick":
		pk := &picker{title: title, multiple: p.Multiple, allowOther: p.AllowOther, callID: callID,
			answer: func(ids []string) { answer(map[string]any{"ids": ids}) }, cancel: cancel}
		for _, it := range p.Items {
			pk.items = append(pk.items, pickItem{id: it.ID, title: it.Title, subtitle: it.Subtitle, detail: it.Detail, chosen: it.Selected})
		}
		pk.other = func() {
			a.overlay = &prompt{label: title + ": ", callID: callID, cancel: cancel,
				done: func(s string) { answer(map[string]any{"text": s}) }}
		}
		a.overlay = pk
	default:
		a.reply(callID, nil, "not_supported", "trex can't show a "+p.Kind+" prompt")
		return
	}
	if timeoutMS > 0 {
		time.AfterFunc(time.Duration(timeoutMS)*time.Millisecond, func() {
			a.post(func() { a.closeLuaPrompt(callID) })
		})
	}
	a.needDraw = true
}

// closeLuaPrompt closes a prompt that ended elsewhere, without answering.
func (a *App) closeLuaPrompt(callID string) {
	switch o := a.overlay.(type) {
	case *prompt:
		if o.callID == callID {
			a.overlay = nil
		}
	case *picker:
		if o.callID == callID {
			a.overlay = nil
		}
	}
	a.needDraw = true
}

type pickItem struct {
	id, title, subtitle, detail string
	chosen                      bool
}

// picker is a list to choose from, for a Lua pick prompt.
type picker struct {
	title      string
	items      []pickItem
	sel, top   int
	multiple   bool
	allowOther bool
	callID     string
	answer     func([]string)
	cancel     func()
	other      func()
}

func (p *picker) fullscreen() bool { return true }

func (p *picker) rows() int {
	n := len(p.items)
	if p.allowOther && !p.multiple {
		n++ // "Other…"
	}
	return n
}

func (p *picker) key(a *App, k input.Key) bool {
	switch {
	case k.Name == "esc" || k.Text == "q" || k.Mods&input.Ctrl != 0 && k.Unshifted == 'c':
		a.overlay = nil
		p.cancel()
	case k.Name == "up" || k.Text == "k":
		p.sel = max(0, p.sel-1)
	case k.Name == "down" || k.Text == "j":
		p.sel = min(p.rows()-1, p.sel+1)
	case k.Name == "home" || k.Text == "g":
		p.sel = 0
	case k.Name == "end" || k.Text == "G":
		p.sel = p.rows() - 1
	case (k.Name == "space" || k.Text == " ") && p.multiple:
		if p.sel < len(p.items) {
			p.items[p.sel].chosen = !p.items[p.sel].chosen
		}
	case k.Name == "enter":
		if p.sel >= len(p.items) {
			p.other()
			return true
		}
		a.overlay = nil
		var ids []string
		if p.multiple {
			for _, it := range p.items {
				if it.chosen {
					ids = append(ids, it.id)
				}
			}
			if ids == nil {
				ids = []string{}
			}
		} else if len(p.items) > 0 {
			ids = []string{p.items[p.sel].id}
		}
		p.answer(ids)
	}
	return true
}

func (p *picker) draw(a *App, g *screen.Grid, area layout.Rect) {
	g.Text(area.X, area.Y, area.X+area.W, p.title, screen.Style{Attrs: screen.Bold})
	help := "enter: choose  esc: cancel"
	if p.multiple {
		help = "space: toggle  enter: done  esc: cancel"
	}
	g.Text(area.X+area.W-screen.StringWidth(help), area.Y, area.X+area.W, help, styleDim)
	h := area.H - 1
	if p.sel < p.top {
		p.top = p.sel
	}
	if p.sel >= p.top+h {
		p.top = p.sel - h + 1
	}
	for i := 0; i < h && p.top+i < p.rows(); i++ {
		idx := p.top + i
		y := area.Y + 1 + i
		st := screen.Style{}
		if idx == p.sel {
			st = styleSelected
			g.Fill(area.X, y, area.W, 1, screen.Cell{Width: 1, Style: st})
		}
		if idx >= len(p.items) {
			g.Text(area.X+2, y, area.X+area.W, "Other…", st)
			continue
		}
		it := p.items[idx]
		mark := ""
		if p.multiple {
			mark = "[ ] "
			if it.chosen {
				mark = "[x] "
			}
		}
		x := g.Text(area.X+2, y, area.X+area.W, mark+it.title, st)
		if it.subtitle != "" {
			sub := st
			sub.Attrs |= screen.Faint
			g.Text(x+2, y, area.X+area.W, it.subtitle, sub)
		}
		if it.detail != "" {
			g.Text(area.X+area.W-screen.StringWidth(it.detail)-1, y, area.X+area.W, it.detail, st)
		}
	}
	_ = fmt.Sprint
	_ = strings.TrimSpace
}
