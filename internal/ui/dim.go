package ui

import (
	"os"
	"strings"

	"trex/internal/layout"
	"trex/internal/screen"
)

// Dimming inactive panes. With TREX_DIM=1, or `:set dim on`, panes without
// focus draw with the faint attribute. It adds no colors: each cell keeps
// the theme colors it has (see colors.go) and only turns faint, as the
// switcher does to the session behind it.

// initialDim reads TREX_DIM.
func initialDim() bool {
	v, ok := parseOnOff(os.Getenv("TREX_DIM"))
	return ok && v
}

// parseOnOff reads a boolean setting: 1, on, true, yes or 0, off, false, no.
func parseOnOff(s string) (v, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "on", "true", "yes":
		return true, true
	case "0", "off", "false", "no":
		return false, true
	}
	return false, false
}

// dimPane says whether to draw a pane faint: dimming is on, the pane
// lacks focus, copy mode isn't on it, and no chooser that shows panes
// (display-panes, the switcher, a picker) is open.
func (a *App) dimPane(block, focused string) bool {
	if !a.dim || block == focused {
		return false
	}
	if a.copy != nil && a.copy.block == block {
		return false
	}
	switch a.overlay.(type) {
	case *displayPanes, *switcher, *picker:
		return false
	}
	return true
}

// dimRect makes every cell in r faint. Bold goes, since faint and bold
// share an SGR reset and many terminals show the pair as plain bold.
func dimRect(g *screen.Grid, r layout.Rect) {
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			if c := g.At(x, y); c != nil {
				c.Style.Attrs |= screen.Faint
				c.Style.Attrs &^= screen.Bold
			}
		}
	}
}

// setOption runs `:set NAME VALUE`.
func (a *App) setOption(name, value string) {
	switch name {
	case "dim":
		v, ok := parseOnOff(value)
		if !ok {
			a.showErrorText("set dim: give on or off")
			return
		}
		a.dim = v
		a.needDraw = true
	case "":
		a.showErrorText("set: give an option, such as set dim on")
	default:
		a.showErrorText("set: unknown option: " + name)
	}
}
