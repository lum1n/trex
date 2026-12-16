package ui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// theme is the outer terminal's colors, learned by asking it (OSC 10, 11,
// 12 and 4). TRex owns its panes, and an owned terminal takes its colors
// from its owner, so programs that ask a pane for its background get the
// real one.
type theme struct {
	fg, bg, cursor string
	palette        map[int]string
}

const themeQuery = "\x1b]10;?\x1b\\\x1b]11;?\x1b\\\x1b]12;?\x1b\\"

func paletteQuery() string {
	var b strings.Builder
	for i := 0; i < 16; i++ {
		fmt.Fprintf(&b, "\x1b]4;%d;?\x1b\\", i)
	}
	return b.String()
}

// parseColor reads an X11 color reply such as rgb:1e1e/2020/3030.
func parseColor(s string) (string, bool) {
	s = strings.TrimPrefix(s, "rgba:")
	s = strings.TrimPrefix(s, "rgb:")
	parts := strings.Split(s, "/")
	if len(parts) < 3 {
		if strings.HasPrefix(s, "#") && len(s) == 7 {
			return s, true
		}
		return "", false
	}
	out := "#"
	for _, p := range parts[:3] {
		if len(p) == 0 || len(p) > 4 {
			return "", false
		}
		v, err := strconv.ParseUint(p, 16, 16)
		if err != nil {
			return "", false
		}
		// Scale 1-4 hex digits to 8 bits.
		max := uint64(1)<<(4*len(p)) - 1
		out += fmt.Sprintf("%02x", v*255/max)
	}
	return out, true
}

// handleOSC records a color reply and schedules sending the theme.
func (a *App) handleOSC(text string) {
	num, rest, ok := strings.Cut(text, ";")
	if !ok {
		return
	}
	if a.theme == nil {
		a.theme = &theme{palette: map[int]string{}}
	}
	switch num {
	case "10", "11", "12":
		c, ok := parseColor(rest)
		if !ok {
			return
		}
		switch num {
		case "10":
			a.theme.fg = c
		case "11":
			a.theme.bg = c
		case "12":
			a.theme.cursor = c
			if accentFromCursor {
				if col, ok := hexColor(c); ok {
					setAccent(col)
					a.renderer.Invalidate()
				}
			}
		}
	case "4":
		idx, col, ok := strings.Cut(rest, ";")
		if !ok {
			return
		}
		i, err := strconv.Atoi(idx)
		c, ok := parseColor(col)
		if err != nil || !ok || i < 0 || i > 255 {
			return
		}
		a.theme.palette[i] = c
	default:
		return
	}
	// Replies come in a burst; send once they stop.
	if a.themeTimer != nil {
		a.themeTimer.Stop()
	}
	a.themeTimer = time.AfterFunc(100*time.Millisecond, func() {
		a.post(func() {
			a.themeSent = map[string]bool{}
			a.sendTheme()
		})
	})
}

func (a *App) themeArgs() map[string]any {
	t := a.theme
	args := map[string]any{}
	if t.fg != "" {
		args["foreground"] = t.fg
	}
	if t.bg != "" {
		args["background"] = t.bg
	}
	if t.cursor != "" {
		args["cursor"] = t.cursor
	}
	var pal []string
	for i := 0; i < 256; i++ {
		if c, ok := t.palette[i]; ok {
			pal = append(pal, fmt.Sprintf("%d=%s", i, c))
		}
	}
	if len(pal) > 0 {
		args["palette"] = pal
	}
	return args
}

// sendTheme gives the theme to every pane that hasn't had it yet.
func (a *App) sendTheme() {
	if a.theme == nil || a.theme.bg == "" && a.theme.fg == "" {
		return
	}
	if a.themeSent == nil {
		a.themeSent = map[string]bool{}
	}
	args := a.themeArgs()
	for id := range a.panes {
		if a.themeSent[id] {
			continue
		}
		a.themeSent[id] = true
		a.call("com.superlogical.terminal.set_theme", a.sess("block_id", id, "args", args), func(_ json.RawMessage, err error) {
			if err != nil {
				logf("set_theme %s: %v", id, err)
			}
		})
	}
}
