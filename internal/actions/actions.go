// Package actions declares TRex's own actions, ships tmux's default key
// bindings as TRex's default layer, and resolves keys against the merged
// keymap that client.keymap returns.
package actions

import (
	"encoding/json"
	"strings"

	"trex/internal/input"
)

// Action is a client action TRex performs itself.
type Action struct {
	Name        string         `json:"name"`
	Kind        string         `json:"kind"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Category    string         `json:"category,omitempty"`
	Args        map[string]any `json:"args,omitempty"`
	Repeats     bool           `json:"repeats,omitempty"`
	// Command is the tmux command name the prompt accepts for it.
	Command string `json:"-"`
}

func enum(vals ...string) map[string]any {
	return map[string]any{"type": "string", "enum": vals}
}

func obj(props map[string]any, required ...string) map[string]any {
	o := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		o["required"] = required
	}
	return o
}

// cwdArg picks where a new shell starts: the focused pane's directory
// (the default) or the home directory.
var cwdArg = enum("pane", "home")

var dirArg = obj(map[string]any{"direction": enum("left", "right", "up", "down")}, "direction")

// All lists TRex's client actions.
var All = []Action{
	{Name: "pane.split", Title: "Split Pane", Category: "Pane", Command: "split-window",
		Description: "Split the focused pane, putting a new shell on the given side. It starts in the focused pane's directory, or the home directory with cwd=home.",
		Args:        obj(map[string]any{"direction": enum("left", "right", "up", "down"), "cwd": cwdArg})},
	{Name: "pane.close", Title: "Close Pane", Category: "Pane", Command: "kill-pane",
		Description: "Close the focused pane after asking.",
		Args:        obj(map[string]any{"confirm": map[string]any{"type": "boolean"}})},
	{Name: "pane.focus", Title: "Focus Pane", Category: "Pane", Command: "select-pane", Args: dirArg, Repeats: true},
	{Name: "pane.focus_next", Title: "Next Pane", Category: "Pane", Command: "next-pane"},
	{Name: "pane.focus_previous", Title: "Previous Pane", Category: "Pane", Command: "previous-pane"},
	{Name: "pane.focus_last", Title: "Last Pane", Category: "Pane", Command: "last-pane"},
	{Name: "pane.zoom", Title: "Zoom Pane", Category: "Pane", Command: "resize-pane -Z"},
	{Name: "pane.resize", Title: "Resize Pane", Category: "Pane", Command: "resize-pane", Repeats: true,
		Args: obj(map[string]any{"direction": enum("left", "right", "up", "down"), "amount": map[string]any{"type": "integer", "minimum": 1}}, "direction")},
	{Name: "pane.swap", Title: "Swap Pane", Category: "Pane", Command: "swap-pane",
		Args: obj(map[string]any{"direction": enum("next", "previous")})},
	{Name: "pane.break", Title: "Break Pane", Category: "Pane", Command: "break-pane",
		Description: "Move the focused pane into a new window of its own.",
		Args:        obj(map[string]any{"cwd": cwdArg})},
	{Name: "pane.float", Title: "Float Pane", Category: "Pane", Command: "float-pane",
		Description: "Move the focused pane into a floating layer."},
	{Name: "pane.popup", Title: "Popup Shell", Category: "Pane", Command: "display-popup",
		Description: "Show or hide the session's scratch shell, a floating pane that keeps running while hidden."},
	{Name: "pane.edit_scrollback", Title: "Edit Scrollback", Category: "Pane", Command: "edit-scrollback",
		Description: "Open the focused pane's screen and scrollback as text in $EDITOR, in a floating pane."},
	{Name: "pane.respawn", Title: "Respawn Pane", Category: "Pane", Command: "respawn-pane",
		Description: "Start the focused pane's program again in its place, after it exited: the command Program Resume chose for it, or a new shell, in the same directory. With kill, also a pane that still runs.",
		Args:        obj(map[string]any{"kill": map[string]any{"type": "boolean"}})},
	{Name: "pane.join", Title: "Join Pane", Category: "Pane", Command: "join-pane",
		Description: "Move the focused pane beside the focused pane of another window.",
		Args: obj(map[string]any{"index": map[string]any{"type": "integer", "minimum": 0},
			"direction": enum("left", "right", "up", "down")}, "index")},
	{Name: "pane.rename", Title: "Rename Pane", Category: "Pane", Command: "select-pane -T"},
	{Name: "pane.display", Title: "Show Pane Numbers", Category: "Pane", Command: "display-panes"},
	{Name: "pane.send_prefix", Title: "Send Prefix", Category: "Pane", Command: "send-prefix",
		Description: "Type the prefix key into the focused pane."},
	{Name: "pane.next_attention", Title: "Next Needing You", Category: "Pane", Command: "next-attention",
		Description: "Focus the next pane that is blocked, failed or finished, or the window that rang."},
	{Name: "client.layout", Title: "Switch Layout", Category: "Client", Command: "layout",
		Description: "Switch to another layout of TRex's chrome, or the next one.",
		Args:        obj(map[string]any{"name": enum("classic", "focus", "tabs", "rail", "island")})},
	{Name: "window.new", Title: "New Window", Category: "Window", Command: "new-window",
		Description: "Open a new window with a shell in the focused pane's directory, or the home directory with cwd=home.",
		Args:        obj(map[string]any{"cwd": cwdArg})},
	{Name: "window.next", Title: "Next Window", Category: "Window", Command: "next-window"},
	{Name: "window.previous", Title: "Previous Window", Category: "Window", Command: "previous-window"},
	{Name: "window.last", Title: "Last Window", Category: "Window", Command: "last-window"},
	{Name: "window.select", Title: "Select Window", Category: "Window", Command: "select-window",
		Args: obj(map[string]any{"index": map[string]any{"type": "integer", "minimum": 0}}, "index")},
	{Name: "window.close", Title: "Close Window", Category: "Window", Command: "kill-window",
		Args: obj(map[string]any{"confirm": map[string]any{"type": "boolean"}})},
	{Name: "window.move", Title: "Move Window", Category: "Window", Command: "move-window", Repeats: true,
		Description: "Move the active window one place left or right in the window list, wrapping at the ends.",
		Args:        obj(map[string]any{"direction": enum("left", "right")}, "direction")},
	{Name: "window.rename", Title: "Rename Window", Category: "Window", Command: "rename-window"},
	{Name: "window.sync", Title: "Synchronize Panes", Category: "Window", Command: "synchronize-panes",
		Description: "Send what you type and paste to every tiled pane in the window, or stop. It toggles without a state.",
		Args:        obj(map[string]any{"state": enum("on", "off", "toggle")})},
	{Name: "window.choose", Title: "Choose Window", Category: "Window", Command: "choose-window"},
	{Name: "session.choose", Title: "Choose Session", Category: "Session", Command: "choose-session"},
	{Name: "session.rename", Title: "Rename Session", Category: "Session", Command: "rename-session"},
	{Name: "session.new", Title: "New Session", Category: "Session", Command: "new-session"},
	{Name: "session.next", Title: "Next Session", Category: "Session", Command: "switch-client -n"},
	{Name: "session.previous", Title: "Previous Session", Category: "Session", Command: "switch-client -p"},
	{Name: "client.detach", Title: "Detach", Category: "Client", Command: "detach-client"},
	{Name: "client.command_prompt", Title: "Command Prompt", Category: "Client", Command: "command-prompt"},
	{Name: "client.palette", Title: "Command Palette", Category: "Client", Command: "command-palette",
		Description: "Find an action by name and run it."},
	{Name: "client.copy_mode", Title: "Copy Mode", Category: "Client", Command: "copy-mode"},
	{Name: "client.hints", Title: "Hints", Category: "Client", Command: "hints",
		Description: "Label the URLs, paths, git hashes and addresses on the focused pane's screen; type a label to copy one, or the label in capitals to open it."},
	{Name: "client.search_all", Title: "Search All Panes", Category: "Client", Command: "search-all",
		Description: "Search the screen and scrollback of every pane in the session, or in every session with scope=all, and list the matching lines. Enter goes to a line in copy mode.",
		Args:        obj(map[string]any{"query": map[string]any{"type": "string"}, "scope": enum("session", "all")})},
	{Name: "client.paste", Title: "Paste Buffer", Category: "Client", Command: "paste-buffer"},
	{Name: "client.list_keys", Title: "List Keys", Category: "Client", Command: "list-keys"},
	{Name: "client.undo_close", Title: "Undo Close", Category: "Client", Command: "undo-close"},
	{Name: "client.refresh", Title: "Redraw", Category: "Client", Command: "refresh-client"},
	{Name: "client.mode.enter", Title: "Enter Mode", Category: "Client",
		Args: obj(map[string]any{"name": map[string]any{"type": "string"}}, "name")},
	{Name: "client.mode.exit", Title: "Exit Mode", Category: "Client"},
	{Name: "client.mode.exit_all", Title: "Exit All Modes", Category: "Client"},
}

func init() {
	for i := range All {
		All[i].Kind = "client"
	}
}

// NeedsArgs reports whether the action has arguments it can't run without.
func (a *Action) NeedsArgs() bool {
	switch r := a.Args["required"].(type) {
	case []string:
		return len(r) > 0
	case []any:
		return len(r) > 0
	}
	return false
}

// Find returns the action named name.
func Find(name string) *Action {
	for i := range All {
		if All[i].Name == name {
			return &All[i]
		}
	}
	return nil
}

// Binding is one key binding.
type Binding struct {
	Keys   []string        `json:"keys"`
	Action string          `json:"action"`
	Args   json.RawMessage `json:"args,omitempty"`
	Mode   string          `json:"mode,omitempty"`
	Source string          `json:"source,omitempty"`
}

func b(keys string, action string, args ...string) Binding {
	bd := Binding{Keys: strings.Split(keys, " "), Action: action}
	if len(args) > 0 {
		bd.Args = json.RawMessage(args[0])
	}
	return bd
}

func modeB(mode, keys, action string, args ...string) Binding {
	bd := b(keys, action, args...)
	bd.Mode = mode
	return bd
}

// Prefix is tmux's prefix key.
const Prefix = "ctrl+b"

// Defaults is TRex's default layer: tmux's default bindings. Keys are
// spelled the way Rex's config reads them: a shifted symbol is shift plus
// its unshifted key, so % is shift+5 and " is shift+'.
func Defaults() []Binding {
	p := Prefix + " "
	bs := []Binding{
		b(p+"shift+5", "pane.split", `{"direction":"right"}`),
		b(p+"shift+'", "pane.split", `{"direction":"down"}`),
		b(p+"x", "pane.close"),
		b(p+"left", "pane.focus", `{"direction":"left"}`),
		b(p+"right", "pane.focus", `{"direction":"right"}`),
		b(p+"up", "pane.focus", `{"direction":"up"}`),
		b(p+"down", "pane.focus", `{"direction":"down"}`),
		b(p+"o", "pane.focus_next"),
		b(p+";", "pane.focus_last"),
		b(p+"z", "pane.zoom"),
		b(p+"ctrl+left", "pane.resize", `{"direction":"left"}`),
		b(p+"ctrl+right", "pane.resize", `{"direction":"right"}`),
		b(p+"ctrl+up", "pane.resize", `{"direction":"up"}`),
		b(p+"ctrl+down", "pane.resize", `{"direction":"down"}`),
		b(p+"alt+left", "pane.resize", `{"direction":"left","amount":5}`),
		b(p+"alt+right", "pane.resize", `{"direction":"right","amount":5}`),
		b(p+"alt+up", "pane.resize", `{"direction":"up","amount":5}`),
		b(p+"alt+down", "pane.resize", `{"direction":"down","amount":5}`),
		b(p+"shift+[", "pane.swap", `{"direction":"previous"}`),
		b(p+"shift+]", "pane.swap", `{"direction":"next"}`),
		b(p+"shift+1", "pane.break"),
		b(p+"q", "pane.display"),
		b(p+"`", "pane.popup"),
		b(p+"e", "pane.edit_scrollback"),
		b(p+Prefix, "pane.send_prefix"),
		b(p+"a", "pane.next_attention"),
		b(p+"shift+l", "client.layout"),
		b(p+"c", "window.new"),
		b(p+"n", "window.next"),
		b(p+"p", "window.previous"),
		b(p+"l", "window.last"),
		b(p+"shift+7", "window.close"),
		b(p+",", "window.rename"),
		b(p+"shift+,", "window.move", `{"direction":"left"}`),
		b(p+"shift+.", "window.move", `{"direction":"right"}`),
		b(p+"w", "window.choose"),
		b(p+"s", "session.choose"),
		b(p+"shift+4", "session.rename"),
		b(p+"shift+9", "session.previous"),
		b(p+"shift+0", "session.next"),
		b(p+"d", "client.detach"),
		b(p+"shift+;", "client.command_prompt"),
		b(p+"space", "client.palette"),
		b(p+"[", "client.copy_mode"),
		b(p+"pageup", "client.copy_mode"),
		b(p+"]", "client.paste"),
		b(p+"u", "client.hints"),
		b(p+"shift+/", "client.list_keys"),
		b(p+"/", "client.search_all"),
		b(p+"r", "client.refresh"),
		b(p+"shift+r", "client.mode.enter", `{"name":"resize"}`),
		modeB("resize", "left", "pane.resize", `{"direction":"left"}`),
		modeB("resize", "right", "pane.resize", `{"direction":"right"}`),
		modeB("resize", "up", "pane.resize", `{"direction":"up"}`),
		modeB("resize", "down", "pane.resize", `{"direction":"down"}`),
		modeB("resize", "h", "pane.resize", `{"direction":"left"}`),
		modeB("resize", "l", "pane.resize", `{"direction":"right"}`),
		modeB("resize", "k", "pane.resize", `{"direction":"up"}`),
		modeB("resize", "j", "pane.resize", `{"direction":"down"}`),
		modeB("resize", "esc", "client.mode.exit"),
		modeB("resize", "enter", "client.mode.exit"),
		modeB("resize", "q", "client.mode.exit"),
	}
	for i := 0; i <= 9; i++ {
		d := string(rune('0' + i))
		bs = append(bs, b(p+d, "window.select", `{"index":`+d+`}`))
	}
	return bs
}

// Mode is a keymap mode.
type Mode struct {
	Name      string     `json:"name"`
	Exclusive bool       `json:"exclusive"`
	Blocked   [][]string `json:"blocked"`
}

// Diagnostic is a keymap problem to show.
type Diagnostic struct {
	Severity string `json:"severity"`
	Source   string `json:"source"`
	Message  string `json:"message"`
	Action   string `json:"action"`
	Key      string `json:"key"`
	Mode     string `json:"mode"`
}

// ServerAction is an action the server offers.
type ServerAction struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

// KeymapResult is the client.keymap result.
type KeymapResult struct {
	Bindings    []Binding      `json:"bindings"`
	Diagnostics []Diagnostic   `json:"diagnostics"`
	Actions     []ServerAction `json:"actions"`
	Modes       []Mode         `json:"modes"`
	Config      struct {
		Path       string `json:"path"`
		Exists     bool   `json:"exists"`
		Generation int    `json:"generation"`
		InstanceID string `json:"instance_id"`
		Hash       string `json:"hash"`
	} `json:"config"`
}

// Request builds the client.keymap request.
func Request() map[string]any {
	return map[string]any{
		"actions":        All,
		"server_actions": "all",
		"defaults":       []map[string]any{{"name": "trex", "bindings": Defaults()}},
	}
}

// Keymap resolves keys.
type Keymap struct {
	bindings []Binding // keys in canonical form
	raw      []Binding // as the server spelled them, same order
	modes    map[string]Mode
	server   map[string]bool
	actions  []ServerAction // as the server listed them
}

// NewKeymap builds a keymap from a client.keymap result.
func NewKeymap(r *KeymapResult) *Keymap {
	k := &Keymap{modes: map[string]Mode{}, server: map[string]bool{}}
	for _, bd := range r.Bindings {
		c := bd
		c.Keys = make([]string, len(bd.Keys))
		for i, key := range bd.Keys {
			c.Keys[i] = input.Canon(key)
		}
		k.bindings = append(k.bindings, c)
		k.raw = append(k.raw, bd)
	}
	for _, m := range r.Modes {
		k.modes[m.Name] = m
	}
	for _, a := range r.Actions {
		k.server[a.Name] = true
	}
	k.actions = r.Actions
	return k
}

// Fallback is a keymap with only the defaults, for when the server can't
// give one.
func Fallback() *Keymap {
	r := &KeymapResult{Bindings: Defaults(), Modes: []Mode{{Name: "resize"}}}
	return NewKeymap(r)
}

// Bindings lists the bindings as the server spelled them.
func (k *Keymap) Bindings() []Binding { return k.raw }

// ServerActions lists the actions the server offers, as it listed them.
func (k *Keymap) ServerActions() []ServerAction { return k.actions }

// KeyFor is the binding that runs an action, as the server spelled it:
// one outside modes before one in a mode, and one without arguments before
// one with. It is nil when no key runs the action.
func (k *Keymap) KeyFor(name string) *Binding {
	var best *Binding
	rank := func(b *Binding) int {
		r := 0
		if b.Mode != "" {
			r += 2
		}
		if len(b.Args) > 0 && string(b.Args) != "null" && string(b.Args) != "{}" {
			r++
		}
		return r
	}
	for i := range k.raw {
		b := &k.raw[i]
		if b.Action != name {
			continue
		}
		if best == nil || rank(b) < rank(best) {
			best = b
		}
	}
	return best
}

// HasMode reports whether the keymap has a mode.
func (k *Keymap) HasMode(name string) bool { _, ok := k.modes[name]; return ok }

// Available reports whether TRex can perform an action.
func (k *Keymap) Available(name string) bool {
	if name == "client.key.forward" || Find(name) != nil {
		return true
	}
	if strings.Contains(name, ".") {
		return k.server[name] || strings.HasPrefix(name, "com.")
	}
	return k.server[name]
}

// Result of a lookup.
type Result int

const (
	None    Result = iota // no binding: the key goes to the pane (or is dropped mid-sequence)
	Partial               // a sequence continues: wait for the next key
	Run                   // run Binding
	Ignore                // an exclusive mode swallows the key
)

// Lookup finds what the key does after the keys in prefix (canonical
// spellings, as returned in an earlier Partial's Matched).
func (k *Keymap) Lookup(mode string, prefix []string, key input.Key) (res Result, bd *Binding, raw *Binding, matched string) {
	spellings := key.Spellings()
	if mode != "" {
		if r, b, rb, m := k.lookupIn(mode, prefix, spellings); r != None {
			return r, b, rb, m
		}
		md := k.modes[mode]
		if md.Exclusive {
			return Ignore, nil, nil, ""
		}
		for _, bl := range md.Blocked {
			if len(bl) == len(prefix)+1 && eqPrefix(bl, prefix) {
				for _, s := range spellings {
					if input.Canon(bl[len(prefix)]) == s {
						return Ignore, nil, nil, ""
					}
				}
			}
		}
	}
	return k.lookupIn("", prefix, spellings)
}

func eqPrefix(keys []string, prefix []string) bool {
	if len(keys) < len(prefix) {
		return false
	}
	for i, p := range prefix {
		if input.Canon(keys[i]) != p {
			return false
		}
	}
	return true
}

func (k *Keymap) lookupIn(mode string, prefix []string, spellings []string) (Result, *Binding, *Binding, string) {
	// Spellings are tried best first; for each, the first available binding wins.
	for _, sp := range spellings {
		for i := range k.bindings {
			bd := &k.bindings[i]
			if bd.Mode != mode || len(bd.Keys) <= len(prefix) || !k.Available(bd.Action) {
				continue
			}
			if !eqPrefix(bd.Keys, prefix) || bd.Keys[len(prefix)] != sp {
				continue
			}
			if len(bd.Keys) == len(prefix)+1 {
				return Run, bd, &k.raw[i], sp
			}
			return Partial, bd, &k.raw[i], sp
		}
	}
	return None, nil, nil, ""
}
