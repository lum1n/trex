package ui

import (
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"trex/internal/hints"
	"trex/internal/input"
	"trex/internal/layout"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

// hintMode labels the URLs, paths, hashes and addresses on the focused
// pane's screen. Typing a label in lower case copies the match; in upper
// case it opens it.
type hintMode struct {
	block   string
	targets []hintTarget
	typed   string
	open    bool
}

type hintTarget struct {
	hints.Match
	row        int // viewport row
	col0, col1 int // columns, col1 exclusive
	label      string
}

var (
	styleHintLabel = screen.Style{FG: screen.Palette(0), BG: screen.Palette(3), Attrs: screen.Bold}
	styleHintMatch = screen.Style{FG: screen.Palette(3), Underline: 1}
)

func (a *App) enterHints() {
	b := a.focusedBlock()
	p := a.panes[b]
	if p == nil {
		return
	}
	if ready, _, _ := p.Status(); !ready {
		return
	}
	cols, rows := p.Size()
	cx, cy := 0, rows-1
	if a.copy != nil && a.copy.block == b {
		cx, cy = a.copy.cx, a.copy.cy
	} else if a.lastLay != nil {
		if lp := a.lastLay.Find(b); lp != nil {
			cur := p.Draw(screen.NewGrid(lp.Rect.W, lp.Rect.H), 0, 0, lp.Rect.W, lp.Rect.H)
			if cur.Visible {
				cx, cy = cur.X, cur.Y
			}
		}
	}
	var ts []hintTarget
	for y := 0; y < rows; y++ {
		line, colOf := rowLine(p.RowText(y))
		for _, m := range hints.Find(line) {
			c1 := cols
			if m.End < len(colOf) {
				c1 = colOf[m.End]
			}
			ts = append(ts, hintTarget{Match: m, row: y, col0: colOf[m.Start], col1: c1})
		}
	}
	if len(ts) == 0 {
		a.showMessage("No hints")
		return
	}
	// Closest to the cursor first, so the likeliest picks get one letter.
	dist := func(t hintTarget) (int, int) {
		dx := 0
		if cx < t.col0 {
			dx = t.col0 - cx
		} else if cx >= t.col1 {
			dx = cx - t.col1 + 1
		}
		return abs(t.row - cy), dx
	}
	sort.SliceStable(ts, func(i, j int) bool {
		yi, xi := dist(ts[i])
		yj, xj := dist(ts[j])
		if yi != yj {
			return yi < yj
		}
		return xi < xj
	})
	labels := hints.Labels(len(ts))
	ts = ts[:len(labels)]
	for i := range ts {
		ts[i].label = labels[i]
	}
	a.overlay = &hintMode{block: b, targets: ts}
}

// rowLine turns a row from RowText into a string and the column each rune
// of it starts at; the line has one rune more at the end, for the column
// after the last.
func rowLine(row []rune) (string, []int) {
	var b strings.Builder
	cols := make([]int, 0, len(row)+1)
	for x, r := range row {
		if r == 0 {
			continue // the tail of a wide character
		}
		b.WriteRune(r)
		cols = append(cols, x)
	}
	cols = append(cols, len(row))
	return b.String(), cols
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func (h *hintMode) fullscreen() bool                              { return false }
func (h *hintMode) draw(a *App, g *screen.Grid, area layout.Rect) {}

func (h *hintMode) key(a *App, k input.Key) bool {
	ctrl := k.Mods&input.Ctrl != 0
	switch {
	case k.Name == "esc" || ctrl && (k.Unshifted == 'c' || k.Unshifted == 'g'):
		a.overlay = nil
	case k.Name == "backspace":
		if h.typed == "" {
			a.overlay = nil
		} else {
			h.typed = h.typed[:len(h.typed)-1]
			if h.typed == "" {
				h.open = false
			}
		}
	case len(k.Text) == 1 && !ctrl && k.Mods&input.Alt == 0 &&
		(k.Text[0] >= 'a' && k.Text[0] <= 'z' || k.Text[0] >= 'A' && k.Text[0] <= 'Z'):
		c := k.Text[0]
		if c <= 'Z' {
			h.open = true
			c += 'a' - 'A'
		}
		h.typed += string(c)
		partial := false
		for _, t := range h.targets {
			if t.label == h.typed {
				a.overlay = nil
				a.pickHint(t.Match, h.open)
				return true
			}
			if strings.HasPrefix(t.label, h.typed) {
				partial = true
			}
		}
		if !partial {
			a.overlay = nil
		}
	}
	// Every other key is swallowed: hint mode doesn't type into the pane.
	return true
}

// drawOver draws the labels over the focused pane.
func (h *hintMode) drawOver(a *App, g *screen.Grid, lw *layout.Window) {
	lp := lw.Find(h.block)
	if lp == nil {
		return
	}
	r := lp.Rect
	for _, t := range h.targets {
		if !strings.HasPrefix(t.label, h.typed) || t.row >= r.H {
			continue
		}
		y := r.Y + t.row
		for x := t.col0; x < t.col1 && x < r.W; x++ {
			if c := g.At(r.X+x, y); c != nil {
				c.Style = styleHintMatch
			}
		}
		label := t.label[len(h.typed):]
		if h.open {
			label = strings.ToUpper(label)
		}
		g.Text(r.X+t.col0, y, r.X+r.W, label, styleHintLabel)
	}
}

// pickHint copies a match, or opens it.
func (a *App) pickHint(m hints.Match, open bool) {
	if open {
		switch {
		case m.Kind == hints.Path:
			a.editInSplit(m.Path, m.Line)
			return
		case m.OpenURL() != "":
			if err := openExternal(m.OpenURL()); err != nil {
				a.showError("open", err)
			}
			return
		}
		// Nothing opens a hash: copy it instead.
	}
	a.setClipboard(m.Text)
	a.showMessage("Copied " + screen.Truncate(m.Text, 60))
}

// openExternal opens a URL on this machine.
func openExternal(url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	cmd := exec.Command(opener, url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// editInSplit opens a file in $EDITOR in a new split beside the focused
// pane, at line if it isn't 0. The editor runs on the pane's machine, in
// its directory, so relative paths mean what they meant there.
func (a *App) editInSplit(path string, line int) {
	focused := a.focusedBlock()
	// The editor comes from the user's login environment; ~ is expanded
	// there, since it's the home directory on the pane's machine.
	script := `f=$1; shift; case $f in "~/"*) f=$HOME/${f#"~/"};; esac; exec ${EDITOR:-vi} "$@" "$f"`
	cmd := []string{"sh", "-c", script, "trex-edit", path}
	if line > 0 {
		cmd = append(cmd, "+"+strconv.Itoa(line))
	}
	opts := map[string]any{"command": cmd}
	if bi := a.blocks[focused]; bi != nil && bi.cwd != "" {
		opts["cwd"] = bi.cwd
	}
	lay := map[string]any{"block": map[string]any{"flavor": rexapi.ShellFlavor, "options": opts}}
	p := a.sess("direction", "horizontal", "side", "after", "layout", lay, "focus", true)
	if focused != "" {
		p["anchor_id"] = focused
	}
	a.call("session.new_split", p, nil)
}
