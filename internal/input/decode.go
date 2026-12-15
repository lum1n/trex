package input

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Event is one decoded input event: a *Key, *Mouse, *Paste or *Focus.
type Event interface{}

// MouseAction says what the mouse did.
type MouseAction int

const (
	Press MouseAction = iota
	Release
	Motion
)

// Mouse is a mouse event in 0-based cells. Button 0 left, 1 middle,
// 2 right, 3 none (motion with no button); Wheel is -1 up, +1 down.
type Mouse struct {
	X, Y   int
	Button int
	Action MouseAction
	Wheel  int
	Mods   Mods
}

// Paste is bracketed paste text.
type Paste struct{ Text string }

// Focus is the outer terminal gaining or losing focus.
type Focus struct{ In bool }

// OSC is an operating system command the terminal sent, such as its reply
// to a color query: Text is what came between ESC ] and the terminator.
type OSC struct{ Text string }

// Decoder turns tty bytes into events.
type Decoder struct {
	buf     []byte
	pasting bool
	paste   bytes.Buffer
}

// Feed adds bytes and returns the events now complete. A lone ESC at the
// end stays buffered; call Flush after a short wait to read it as Escape.
func (d *Decoder) Feed(p []byte) []Event {
	d.buf = append(d.buf, p...)
	return d.decode(false)
}

// Pending reports whether bytes are waiting for more input.
func (d *Decoder) Pending() bool { return len(d.buf) > 0 }

// Flush reads whatever is buffered as complete.
func (d *Decoder) Flush() []Event { return d.decode(true) }

func (d *Decoder) decode(final bool) []Event {
	var out []Event
	for len(d.buf) > 0 {
		if d.pasting {
			i := bytes.Index(d.buf, []byte("\x1b[201~"))
			if i < 0 {
				// Keep a tail that may be the start of the end marker.
				keep := 0
				for k := 1; k < 6 && k <= len(d.buf); k++ {
					if bytes.HasPrefix([]byte("\x1b[201~"), d.buf[len(d.buf)-k:]) {
						keep = k
					}
				}
				d.paste.Write(d.buf[:len(d.buf)-keep])
				d.buf = d.buf[len(d.buf)-keep:]
				break
			}
			d.paste.Write(d.buf[:i])
			d.buf = d.buf[i+6:]
			d.pasting = false
			out = append(out, &Paste{Text: d.paste.String()})
			d.paste.Reset()
			continue
		}
		ev, n := d.one(final)
		if n == 0 {
			break
		}
		d.buf = d.buf[n:]
		if ev != nil {
			out = append(out, ev)
		}
	}
	return out
}

// one decodes one event from the front of d.buf. n == 0 means it needs
// more bytes.
func (d *Decoder) one(final bool) (Event, int) {
	b := d.buf
	c := b[0]
	if c == 0x1b {
		if len(b) == 1 {
			if final {
				k := NamedKey("escape", "esc", 0)
				return &k, 1
			}
			return nil, 0
		}
		switch b[1] {
		case '[':
			return d.csi(b, final)
		case ']':
			return d.osc(b, final)
		case 'O':
			if len(b) < 3 {
				if final {
					k := CharKey('O', Alt)
					return &k, 2
				}
				return nil, 0
			}
			if k, ok := ss3Keys[b[2]]; ok {
				return &k, 3
			}
			return nil, 3
		case 0x1b:
			// ESC ESC: alt+escape, or a lone escape before another sequence.
			if len(b) >= 3 && (b[2] == '[' || b[2] == 'O') {
				k := NamedKey("escape", "esc", 0)
				return &k, 1
			}
			k := NamedKey("escape", "esc", Alt)
			return &k, 2
		}
		// Alt + key.
		ev, n := d.plain(b[1:], final)
		if n == 0 {
			return nil, 0
		}
		if k, ok := ev.(*Key); ok {
			k.Mods |= Alt // text stays: alt+x types x with alt held
			return k, n + 1
		}
		return ev, n + 1
	}
	return d.plain(b, final)
}

func (d *Decoder) plain(b []byte, final bool) (Event, int) {
	c := b[0]
	switch {
	case c == '\r' || c == '\n':
		k := NamedKey("enter", "enter", 0)
		return &k, 1
	case c == '\t':
		k := NamedKey("tab", "tab", 0)
		return &k, 1
	case c == 0x7f || c == 0x08:
		k := NamedKey("backspace", "backspace", 0)
		if c == 0x08 {
			k = CtrlKey('h', 0)
		}
		return &k, 1
	case c == 0:
		k := CtrlKey(' ', 0)
		return &k, 1
	case c < 0x1b:
		k := CtrlKey(rune('a'+c-1), 0)
		return &k, 1
	case c == 0x1b:
		k := NamedKey("escape", "esc", 0)
		return &k, 1
	case c < 0x20:
		k := CtrlKey(rune([]byte{'\\', ']', '^', '_'}[c-0x1c]), 0)
		return &k, 1
	}
	if !utf8.FullRune(b) {
		if final {
			return nil, len(b)
		}
		return nil, 0
	}
	r, n := utf8.DecodeRune(b)
	k := CharKey(r, 0)
	return &k, n
}

var ss3Keys = map[byte]Key{
	'A': NamedKey("arrow_up", "up", 0), 'B': NamedKey("arrow_down", "down", 0),
	'C': NamedKey("arrow_right", "right", 0), 'D': NamedKey("arrow_left", "left", 0),
	'H': NamedKey("home", "home", 0), 'F': NamedKey("end", "end", 0),
	'P': NamedKey("f1", "f1", 0), 'Q': NamedKey("f2", "f2", 0),
	'R': NamedKey("f3", "f3", 0), 'S': NamedKey("f4", "f4", 0),
}

var csiLetter = map[byte][2]string{
	'A': {"arrow_up", "up"}, 'B': {"arrow_down", "down"}, 'C': {"arrow_right", "right"},
	'D': {"arrow_left", "left"}, 'H': {"home", "home"}, 'F': {"end", "end"},
	'P': {"f1", "f1"}, 'Q': {"f2", "f2"}, 'R': {"f3", "f3"}, 'S': {"f4", "f4"},
	'E': {"numpad_begin", "kp_begin"},
}

var csiTilde = map[int][2]string{
	1: {"home", "home"}, 2: {"insert", "insert"}, 3: {"delete", "delete"}, 4: {"end", "end"},
	5: {"page_up", "pageup"}, 6: {"page_down", "pagedown"}, 7: {"home", "home"}, 8: {"end", "end"},
	11: {"f1", "f1"}, 12: {"f2", "f2"}, 13: {"f3", "f3"}, 14: {"f4", "f4"}, 15: {"f5", "f5"},
	17: {"f6", "f6"}, 18: {"f7", "f7"}, 19: {"f8", "f8"}, 20: {"f9", "f9"}, 21: {"f10", "f10"},
	23: {"f11", "f11"}, 24: {"f12", "f12"}, 25: {"f13", "f13"}, 26: {"f14", "f14"},
	28: {"f15", "f15"}, 29: {"f16", "f16"}, 31: {"f17", "f17"}, 32: {"f18", "f18"},
	33: {"f19", "f19"}, 34: {"f20", "f20"},
}

// kitty functional key codes (CSI u).
var kittyKeys = map[int][2]string{
	27: {"escape", "esc"}, 13: {"enter", "enter"}, 9: {"tab", "tab"}, 127: {"backspace", "backspace"},
	57399: {"numpad_0", "kp_0"}, 57400: {"numpad_1", "kp_1"}, 57401: {"numpad_2", "kp_2"},
	57402: {"numpad_3", "kp_3"}, 57403: {"numpad_4", "kp_4"}, 57404: {"numpad_5", "kp_5"},
	57405: {"numpad_6", "kp_6"}, 57406: {"numpad_7", "kp_7"}, 57407: {"numpad_8", "kp_8"},
	57408: {"numpad_9", "kp_9"}, 57409: {"numpad_decimal", "kp_decimal"},
	57410: {"numpad_divide", "kp_divide"}, 57411: {"numpad_multiply", "kp_multiply"},
	57412: {"numpad_subtract", "kp_subtract"}, 57413: {"numpad_add", "kp_add"},
	57414: {"numpad_enter", "kp_enter"}, 57415: {"numpad_equal", "kp_equal"},
	57358: {"caps_lock", "caps_lock"}, 57359: {"scroll_lock", "scroll_lock"},
	57360: {"num_lock", "num_lock"}, 57361: {"print_screen", "print_screen"},
	57362: {"pause", "pause"}, 57363: {"context_menu", "menu"},
}

// modsFromParam reads an xterm/kitty modifier parameter (1 + bits).
func modsFromParam(v int) Mods {
	if v < 1 {
		return 0
	}
	v--
	var m Mods
	if v&1 != 0 {
		m |= Shift
	}
	if v&2 != 0 {
		m |= Alt
	}
	if v&4 != 0 {
		m |= Ctrl
	}
	if v&8 != 0 {
		m |= Super
	}
	return m
}

func (d *Decoder) csi(b []byte, final bool) (Event, int) {
	// Find the final byte (0x40..0x7e) after parameters.
	end := -1
	for i := 2; i < len(b); i++ {
		if b[i] >= 0x40 && b[i] <= 0x7e {
			end = i
			break
		}
		if b[i] < 0x20 {
			// Broken sequence: drop the ESC [ and go on.
			return nil, 2
		}
	}
	if end < 0 {
		if final || len(b) > 64 {
			k := CharKey('[', Alt)
			return &k, 2
		}
		return nil, 0
	}
	n := end + 1
	params := string(b[2:end])
	fin := b[end]

	if strings.HasPrefix(params, "<") && (fin == 'M' || fin == 'm') {
		return parseSGRMouse(params[1:], fin), n
	}
	if params == "" && fin == 'I' {
		return &Focus{In: true}, n
	}
	if params == "" && fin == 'O' {
		return &Focus{In: false}, n
	}
	if params == "200" && fin == '~' {
		d.pasting = true
		return nil, n
	}
	if fin == 'Z' {
		k := NamedKey("tab", "tab", Shift)
		return &k, n
	}
	if len(params) > 0 && (params[0] == '?' || params[0] == '>' || params[0] == '=') {
		return nil, n // a reply to a query we sent; ignore
	}
	fields := strings.Split(params, ";")
	num := func(i int) int {
		if i >= len(fields) {
			return 0
		}
		s := fields[i]
		if j := strings.IndexByte(s, ':'); j >= 0 {
			s = s[:j]
		}
		v, _ := strconv.Atoi(s)
		return v
	}
	mods := modsFromParam(num(1))
	repeat := false
	if len(fields) > 1 {
		if sub := strings.Split(fields[1], ":"); len(sub) > 1 && sub[1] == "2" {
			repeat = true
		} else if len(sub) > 1 && sub[1] == "3" {
			return nil, n // key release
		}
	}
	switch fin {
	case '~':
		if names, ok := csiTilde[num(0)]; ok {
			k := NamedKey(names[0], names[1], mods)
			k.Repeat = repeat
			return &k, n
		}
		return nil, n
	case 'u':
		return kittyKey(fields, mods, repeat), n
	}
	if names, ok := csiLetter[fin]; ok {
		k := NamedKey(names[0], names[1], mods)
		k.Repeat = repeat
		return &k, n
	}
	return nil, n
}

func kittyKey(fields []string, mods Mods, repeat bool) Event {
	codes := strings.Split(fields[0], ":")
	code, _ := strconv.Atoi(codes[0])
	var shifted int
	if len(codes) > 1 && codes[1] != "" {
		shifted, _ = strconv.Atoi(codes[1])
	}
	var text string
	if len(fields) > 2 {
		for _, cp := range strings.Split(fields[2], ":") {
			v, _ := strconv.Atoi(cp)
			if v > 0 {
				text += string(rune(v))
			}
		}
	}
	if names, ok := kittyKeys[code]; ok {
		k := NamedKey(names[0], names[1], mods)
		k.Repeat = repeat
		return &k
	}
	if code >= 57344 && code <= 63743 {
		return nil // other private-use functional keys (modifiers etc.)
	}
	r := rune(code)
	var k Key
	switch {
	case mods&(Ctrl|Alt|Super) != 0 && text == "":
		// A shortcut: no text.
		k = CharKey(r, mods&^Shift)
		k.Mods = mods
		k.Text = ""
		k.Consumed = 0
	default:
		tr := r
		if mods&Shift != 0 && shifted != 0 {
			tr = rune(shifted)
		} else if mods&Shift != 0 && r >= 'a' && r <= 'z' {
			tr = r - 'a' + 'A'
		}
		k = CharKey(tr, mods&^Shift)
		k.Mods |= mods
		if text != "" {
			k.Text = text
		}
	}
	k.Repeat = repeat
	return &k
}

func parseSGRMouse(p string, fin byte) Event {
	f := strings.Split(p, ";")
	if len(f) != 3 {
		return nil
	}
	cb, _ := strconv.Atoi(f[0])
	x, _ := strconv.Atoi(f[1])
	y, _ := strconv.Atoi(f[2])
	m := &Mouse{X: x - 1, Y: y - 1}
	if cb&4 != 0 {
		m.Mods |= Shift
	}
	if cb&8 != 0 {
		m.Mods |= Alt
	}
	if cb&16 != 0 {
		m.Mods |= Ctrl
	}
	btn := cb & 3
	switch {
	case cb&64 != 0:
		if btn == 0 {
			m.Wheel = -1
		} else if btn == 1 {
			m.Wheel = 1
		} else {
			return nil // horizontal wheel
		}
		m.Action = Press
	case cb&32 != 0:
		m.Action = Motion
		m.Button = btn
	default:
		m.Button = btn
		if fin == 'm' {
			m.Action = Release
		} else {
			m.Action = Press
		}
	}
	return m
}

// osc reads ESC ] ... (BEL or ESC \).
func (d *Decoder) osc(b []byte, final bool) (Event, int) {
	for i := 2; i < len(b); i++ {
		switch {
		case b[i] == 0x07:
			return &OSC{Text: string(b[2:i])}, i + 1
		case b[i] == 0x1b && i+1 < len(b) && b[i+1] == '\\':
			return &OSC{Text: string(b[2:i])}, i + 2
		case b[i] == 0x1b && i+1 < len(b):
			// Broken: drop what we have.
			return nil, i
		}
	}
	if final || len(b) > 4096 {
		k := CharKey(']', Alt)
		return &k, 2
	}
	return nil, 0
}
