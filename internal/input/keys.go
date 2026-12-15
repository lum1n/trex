// Package input decodes what a terminal sends (keys, mouse, paste, focus)
// into events, and spells keys the way Rex's keymap does.
package input

import (
	"sort"
	"strings"
	"unicode"
)

// Mods is a set of modifier keys.
type Mods uint8

const (
	Shift Mods = 1 << iota
	Ctrl
	Alt
	Super
)

// String spells mods for client.key: shift+ctrl+alt+super order.
func (m Mods) String() string {
	var p []string
	if m&Shift != 0 {
		p = append(p, "shift")
	}
	if m&Ctrl != 0 {
		p = append(p, "ctrl")
	}
	if m&Alt != 0 {
		p = append(p, "alt")
	}
	if m&Super != 0 {
		p = append(p, "super")
	}
	return strings.Join(p, "+")
}

// Key is one key press.
type Key struct {
	Code      string // Rex physical key name, such as key_a or arrow_up
	Name      string // keymap name for keys without text, such as up or esc
	Mods      Mods
	Consumed  Mods // modifiers used up producing Text
	Text      string
	Unshifted rune
	Repeat    bool
}

// Payload is the key object for client.key.
func (k Key) Payload() map[string]any {
	action := "press"
	if k.Repeat {
		action = "repeat"
	}
	return map[string]any{
		"key":                 k.Code,
		"mods":                k.Mods.String(),
		"consumed_mods":       k.Consumed.String(),
		"text":                k.Text,
		"unshifted_codepoint": int(k.Unshifted),
		"composing":           false,
		"action":              action,
	}
}

// Spellings lists how a keymap could name this key, best first, each in
// canonical form (see Canon).
func (k Key) Spellings() []string {
	var out []string
	add := func(m Mods, name string) {
		if name == "" {
			return
		}
		s := Canon(join(m, name))
		for _, o := range out {
			if o == s {
				return
			}
		}
		out = append(out, s)
	}
	if k.Name != "" {
		add(k.Mods, k.Name)
		return out
	}
	if k.Text != "" && len([]rune(k.Text)) == 1 {
		r := []rune(k.Text)[0]
		if unicode.IsLetter(r) {
			// Rex reads "C" as "c", so a capital is shift+c.
			add(k.Mods, string(unicode.ToLower(r)))
			return out
		}
		add(k.Mods&^k.Consumed, k.Text)
		if k.Unshifted != 0 {
			add(k.Mods, string(k.Unshifted))
		}
		add(k.Mods, k.Text)
		return out
	}
	if k.Unshifted != 0 {
		add(k.Mods, keyName(k.Unshifted))
	}
	return out
}

func keyName(r rune) string {
	if r == ' ' {
		return "space"
	}
	return string(unicode.ToLower(r))
}

func join(m Mods, name string) string {
	if m == 0 {
		return name
	}
	return m.String() + "+" + name
}

var aliases = map[string]string{
	"escape": "esc", "return": "enter", "page_up": "pageup", "page_down": "pagedown",
	"pgup": "pageup", "pgdn": "pagedown", "arrow_up": "up", "arrow_down": "down",
	"arrow_left": "left", "arrow_right": "right", "del": "delete", "ins": "insert",
	"bs": "backspace", "cmd": "super", "command": "super", "control": "ctrl",
	"option": "alt", "opt": "alt", "meta": "alt", "plus": "+", " ": "space",
}

var modOrder = map[string]int{"shift": 0, "ctrl": 1, "alt": 2, "super": 3}

// Canon puts a key spelling such as "Ctrl+Shift+Up" into one form, so two
// spellings of the same key compare equal.
func Canon(s string) string {
	if s == "+" {
		return "+"
	}
	parts := strings.Split(s, "+")
	// "ctrl++" means ctrl and the plus key.
	if strings.HasSuffix(s, "++") {
		parts = append(strings.Split(strings.TrimSuffix(s, "++"), "+"), "+")
	}
	key := parts[len(parts)-1]
	if len([]rune(key)) > 1 {
		key = strings.ToLower(key)
	} else {
		key = strings.ToLower(key)
	}
	if a, ok := aliases[key]; ok {
		key = a
	}
	var mods []string
	seen := map[string]bool{}
	for _, m := range parts[:len(parts)-1] {
		m = strings.ToLower(m)
		if a, ok := aliases[m]; ok {
			m = a
		}
		if !seen[m] {
			seen[m] = true
			mods = append(mods, m)
		}
	}
	sort.Slice(mods, func(i, j int) bool {
		oi, ok1 := modOrder[mods[i]]
		oj, ok2 := modOrder[mods[j]]
		if !ok1 {
			oi = 10
		}
		if !ok2 {
			oj = 10
		}
		if oi != oj {
			return oi < oj
		}
		return mods[i] < mods[j]
	})
	if len(mods) == 0 {
		return key
	}
	return strings.Join(mods, "+") + "+" + key
}

// usKeys maps a character to its physical key on a US keyboard and
// whether it needs shift.
var usKeys = map[rune]struct {
	code  string
	shift bool
	base  rune
}{}

func init() {
	for r := 'a'; r <= 'z'; r++ {
		usKeys[r] = struct {
			code  string
			shift bool
			base  rune
		}{"key_" + string(r), false, r}
		usKeys[unicode.ToUpper(r)] = struct {
			code  string
			shift bool
			base  rune
		}{"key_" + string(r), true, r}
	}
	plain := map[rune]string{
		'0': "digit_0", '1': "digit_1", '2': "digit_2", '3': "digit_3", '4': "digit_4",
		'5': "digit_5", '6': "digit_6", '7': "digit_7", '8': "digit_8", '9': "digit_9",
		'`': "backquote", '-': "minus", '=': "equal", '[': "bracket_left", ']': "bracket_right",
		'\\': "backslash", ';': "semicolon", '\'': "quote", ',': "comma", '.': "period",
		'/': "slash", ' ': "space",
	}
	for r, c := range plain {
		usKeys[r] = struct {
			code  string
			shift bool
			base  rune
		}{c, false, r}
	}
	shifted := map[rune]rune{
		'~': '`', '!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7',
		'*': '8', '(': '9', ')': '0', '_': '-', '+': '=', '{': '[', '}': ']', '|': '\\',
		':': ';', '"': '\'', '<': ',', '>': '.', '?': '/',
	}
	for r, b := range shifted {
		usKeys[r] = struct {
			code  string
			shift bool
			base  rune
		}{plain[b], true, b}
	}
}

// CharKey makes the key event for typing r with extra modifiers.
func CharKey(r rune, mods Mods) Key {
	k := Key{Text: string(r), Code: "unidentified", Unshifted: r, Mods: mods}
	if u, ok := usKeys[r]; ok {
		k.Code = u.code
		k.Unshifted = u.base
		if u.shift {
			k.Mods |= Shift
			k.Consumed |= Shift
		}
	} else if unicode.IsUpper(r) {
		k.Unshifted = unicode.ToLower(r)
		k.Mods |= Shift
		k.Consumed |= Shift
	}
	if r == ' ' {
		k.Name = ""
	}
	return k
}

// CtrlKey makes ctrl plus a letter or symbol, which types no text.
func CtrlKey(r rune, mods Mods) Key {
	k := CharKey(r, mods|Ctrl)
	k.Text = ""
	k.Consumed = 0
	return k
}

// NamedKey makes a key that has no text, such as an arrow.
func NamedKey(code, name string, mods Mods) Key {
	return Key{Code: code, Name: name, Mods: mods}
}
