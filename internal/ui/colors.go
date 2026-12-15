package ui

import (
	"os"
	"strconv"
	"strings"

	"trex/internal/screen"
)

// TRex takes its colors from the terminal's theme. It picks no hues of
// its own for decoration:
//
//   - emphasis is bold in the theme's foreground, or the accent if one is
//     set with TREX_ACCENT;
//   - pills are reverse video: the theme's foreground and background
//     swapped, so they read well in light and dark themes alike;
//   - quiet text and frames use palette 8 ("bright black"), which themes
//     define as their muted color;
//   - hue appears only where it means something, from the theme's own
//     palette: yellow when something waits for you, red for errors and
//     bells, green for finished work.
//
// TREX_ACCENT picks an accent: "cursor" for the terminal's cursor color
// (many themes use it as their accent), a palette number such as 4, or
// #rrggbb.

var (
	accent           screen.Color // ColorDefault means the theme's foreground
	accentFromCursor bool

	muted = screen.Palette(8)

	// Pill colors. pillAccent is reverse video in the accent; pillMuted is
	// a quiet fill for things like the active window.
	pillAccent screen.Color
	pillMuted  = screen.Color{Kind: screen.ColorPalette, V: 8}
	pillYellow = screen.Palette(3)
	pillRed    = screen.Palette(1)
	pillGreenC = screen.Palette(2)
	pillBlue   screen.Color // informational: the accent
	pillGrey   screen.Color // the active window
	pillCyan   screen.Color // copy mode: the accent

	stText   = screen.Style{}
	stGrey   = screen.Style{FG: muted}
	stYellow = screen.Style{FG: screen.Palette(3), Attrs: screen.Bold}
	stGreen  = screen.Style{FG: screen.Palette(2)}
	stRed    = screen.Style{FG: screen.Palette(1), Attrs: screen.Bold}
	stAccent screen.Style
	stBlue   screen.Style // "working": the accent, not a hue of its own

	styleAccent    screen.Style
	styleAccentB   screen.Style
	styleFrame     = screen.Style{FG: muted}
	styleHint      = screen.Style{FG: muted}
	styleRowSel    = screen.Style{Attrs: screen.Bold}
	styleTab       = screen.Style{FG: muted}
	styleTabActive screen.Style
	styleMutedFill = screen.Style{BG: muted}

	styleBorder       = screen.Style{FG: muted}
	styleBorderActive screen.Style
	styleDim          = screen.Style{Attrs: screen.Faint}
	styleMessage      = screen.Style{Attrs: screen.Inverse}
	styleCopyPos      screen.Style
	styleSelected     = screen.Style{Attrs: screen.Inverse}
	stylePaneNum      = screen.Style{FG: muted, Attrs: screen.Bold}
	stylePaneNumAct   screen.Style
)

func init() {
	switch v := strings.TrimSpace(os.Getenv("TREX_ACCENT")); {
	case v == "cursor":
		accentFromCursor = true
	case strings.HasPrefix(v, "#") && len(v) == 7:
		if n, err := strconv.ParseUint(v[1:], 16, 32); err == nil {
			accent = screen.Color{Kind: screen.ColorRGB, V: uint32(n)}
		}
	case v != "":
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n < 256 {
			accent = screen.Palette(uint8(n))
		}
	}
	restyle()
}

// setAccent changes the accent, such as when the terminal reports its
// cursor color.
func setAccent(c screen.Color) {
	accent = c
	restyle()
}

func restyle() {
	stAccent = screen.Style{FG: accent, Attrs: screen.Bold}
	stBlue = screen.Style{FG: accent}
	styleAccent = screen.Style{FG: accent}
	styleAccentB = stAccent
	styleBorderActive = screen.Style{FG: accent}
	stylePaneNumAct = screen.Style{FG: accent, Attrs: screen.Bold}
	styleCopyPos = screen.Style{FG: accent, Attrs: screen.Inverse}
	styleTabActive = screen.Style{FG: accent, Attrs: screen.Inverse | screen.Bold}
	pillAccent = accent
	pillBlue = accent
	pillCyan = accent
	pillGrey = pillMuted
}

// pillStyles gives a pill's edge and body styles for a color. The body is
// reverse video, so its text is the theme's background on the color; the
// muted pill instead fills with palette 8 behind normal text, since
// reverse grey is hard to read in many themes.
func pillStyles(c screen.Color) (edge, body screen.Style) {
	if c == pillMuted {
		return screen.Style{FG: muted}, screen.Style{BG: muted, Attrs: screen.Bold}
	}
	return screen.Style{FG: c}, screen.Style{FG: c, Attrs: screen.Inverse | screen.Bold}
}

// hexColor reads #rrggbb.
func hexColor(s string) (screen.Color, bool) {
	if len(s) != 7 || s[0] != '#' {
		return screen.Color{}, false
	}
	n, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return screen.Color{}, false
	}
	return screen.Color{Kind: screen.ColorRGB, V: uint32(n)}, true
}
