// Package screen is a grid of styled cells and a renderer that sends only
// the cells that changed to the terminal.
package screen

import (
	"bytes"
	"strconv"
)

// ColorKind says how to read a Color.
type ColorKind uint8

const (
	ColorDefault ColorKind = iota
	ColorPalette
	ColorRGB
)

// Color is a terminal color.
type Color struct {
	Kind ColorKind
	V    uint32 // palette index, or 0xRRGGBB
}

// Palette and RGB build colors.
func Palette(i uint8) Color     { return Color{ColorPalette, uint32(i)} }
func RGB(r, g, b uint8) Color   { return Color{ColorRGB, uint32(r)<<16 | uint32(g)<<8 | uint32(b)} }
func (c Color) IsDefault() bool { return c.Kind == ColorDefault }

// Attr is a set of text attributes.
type Attr uint16

const (
	Bold Attr = 1 << iota
	Faint
	Italic
	Blink
	Inverse
	Invisible
	Strike
	Overline
)

// Style is how a cell looks.
type Style struct {
	FG, BG, UL Color
	Attrs      Attr
	Underline  uint8 // 0 none, 1 single, 2 double, 3 curly, 4 dotted, 5 dashed
	Link       string
}

// Cell is one cell. Text "" with Width 0 is the tail of a wide character
// in the cell to its left. Text "" with Width 1 is blank.
type Cell struct {
	Text  string
	Width uint8
	Style Style
}

// Blank is an empty cell.
var Blank = Cell{Width: 1}

// Grid is a rectangle of cells.
type Grid struct {
	W, H  int
	Cells []Cell
}

// NewGrid makes a blank grid.
func NewGrid(w, h int) *Grid {
	g := &Grid{W: w, H: h, Cells: make([]Cell, w*h)}
	g.Clear(Blank)
	return g
}

// Clear fills the grid with c.
func (g *Grid) Clear(c Cell) {
	for i := range g.Cells {
		g.Cells[i] = c
	}
}

// At returns the cell at x, y.
func (g *Grid) At(x, y int) *Cell {
	if x < 0 || y < 0 || x >= g.W || y >= g.H {
		return nil
	}
	return &g.Cells[y*g.W+x]
}

// Set puts c at x, y, keeping wide characters whole: a wide character
// cut by the edge or by another cell becomes blanks.
func (g *Grid) Set(x, y int, c Cell) {
	if x < 0 || y < 0 || x >= g.W || y >= g.H {
		return
	}
	i := y*g.W + x
	// Overwriting the tail of a wide char: blank its head.
	if g.Cells[i].Width == 0 && x > 0 {
		g.Cells[i-1] = Cell{Width: 1, Style: g.Cells[i-1].Style}
	}
	// Overwriting a wide head: blank its tail.
	if g.Cells[i].Width == 2 && x+1 < g.W {
		g.Cells[i+1] = Cell{Width: 1, Style: g.Cells[i+1].Style}
	}
	if c.Width == 2 {
		if x+1 >= g.W {
			c = Cell{Width: 1, Style: c.Style}
		} else {
			if g.Cells[i+1].Width == 2 && x+2 < g.W {
				g.Cells[i+2] = Cell{Width: 1, Style: g.Cells[i+2].Style}
			}
			g.Cells[i+1] = Cell{Width: 0, Style: c.Style}
		}
	}
	g.Cells[i] = c
}

// Text writes a string at x, y with one style and returns the column after it.
// It stops at maxX.
func (g *Grid) Text(x, y, maxX int, s string, st Style) int {
	for _, r := range s {
		w := RuneWidth(r)
		if w == 0 {
			continue
		}
		if x+w > maxX {
			break
		}
		g.Set(x, y, Cell{Text: string(r), Width: uint8(w), Style: st})
		x += w
	}
	return x
}

// Fill sets every cell in a rectangle.
func (g *Grid) Fill(x, y, w, h int, c Cell) {
	for yy := y; yy < y+h; yy++ {
		for xx := x; xx < x+w; xx++ {
			g.Set(xx, yy, c)
		}
	}
}

// Cursor is where the terminal's cursor goes after a frame.
type Cursor struct {
	Visible bool
	X, Y    int
	Shape   int // DECSCUSR value; 0 leaves it alone
}

// Renderer writes frames to a terminal, sending only what changed.
type Renderer struct {
	prev     *Grid
	cur      Style
	curValid bool
	buf      bytes.Buffer
	cursor   Cursor
	Sync     bool // wrap frames in synchronized output
}

// Invalidate makes the next frame redraw everything.
func (r *Renderer) Invalidate() { r.prev = nil }

// Frame returns the bytes that turn the last frame into g.
func (r *Renderer) Frame(g *Grid, cur Cursor) []byte {
	b := &r.buf
	b.Reset()
	if r.Sync {
		b.WriteString("\x1b[?2026h")
	}
	b.WriteString("\x1b[?25l")
	full := r.prev == nil || r.prev.W != g.W || r.prev.H != g.H
	if full {
		b.WriteString("\x1b[0m\x1b[H\x1b[2J")
		r.curValid = false
		r.cur = Style{}
	}
	px, py := -1, -1 // where the terminal's cursor is, if known
	for y := 0; y < g.H; y++ {
		for x := 0; x < g.W; x++ {
			c := g.Cells[y*g.W+x]
			if c.Width == 0 {
				continue
			}
			if !full {
				p := r.prev.Cells[y*g.W+x]
				if cellEqual(p, c) && !(c.Width == 2 && x+1 < g.W && !cellEqual(r.prev.Cells[y*g.W+x+1], g.Cells[y*g.W+x+1])) {
					continue
				}
			}
			if px != x || py != y {
				b.WriteString("\x1b[")
				b.WriteString(strconv.Itoa(y + 1))
				b.WriteByte(';')
				b.WriteString(strconv.Itoa(x + 1))
				b.WriteByte('H')
			}
			r.setStyle(b, c.Style)
			if c.Text == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(c.Text)
			}
			px, py = x+int(c.Width), y
			if px >= g.W {
				px = -1 // pending wrap: position unknown
			}
		}
	}
	if r.cur.Link != "" {
		b.WriteString("\x1b]8;;\x1b\\")
		r.cur.Link = ""
	}
	if cur.Shape != 0 && cur.Shape != r.cursor.Shape {
		b.WriteString("\x1b[" + strconv.Itoa(cur.Shape) + " q")
	}
	if cur.Visible {
		b.WriteString("\x1b[" + strconv.Itoa(cur.Y+1) + ";" + strconv.Itoa(cur.X+1) + "H\x1b[?25h")
	}
	if r.Sync {
		b.WriteString("\x1b[?2026l")
	}
	r.cursor = cur
	if r.prev == nil || r.prev.W != g.W || r.prev.H != g.H {
		r.prev = NewGrid(g.W, g.H)
	}
	copy(r.prev.Cells, g.Cells)
	return b.Bytes()
}

func cellEqual(a, b Cell) bool {
	return a.Text == b.Text && a.Width == b.Width && a.Style == b.Style
}

func (r *Renderer) setStyle(b *bytes.Buffer, s Style) {
	if r.curValid && s == r.cur {
		return
	}
	if s.Link != r.cur.Link || !r.curValid {
		if s.Link != "" {
			b.WriteString("\x1b]8;;" + s.Link + "\x1b\\")
		} else if r.cur.Link != "" || !r.curValid {
			b.WriteString("\x1b]8;;\x1b\\")
		}
	}
	b.WriteString("\x1b[0")
	a := s.Attrs
	if a&Bold != 0 {
		b.WriteString(";1")
	}
	if a&Faint != 0 {
		b.WriteString(";2")
	}
	if a&Italic != 0 {
		b.WriteString(";3")
	}
	if s.Underline != 0 {
		if s.Underline == 1 {
			b.WriteString(";4")
		} else {
			b.WriteString(";4:" + strconv.Itoa(int(s.Underline)))
		}
	}
	if a&Blink != 0 {
		b.WriteString(";5")
	}
	if a&Inverse != 0 {
		b.WriteString(";7")
	}
	if a&Invisible != 0 {
		b.WriteString(";8")
	}
	if a&Strike != 0 {
		b.WriteString(";9")
	}
	if a&Overline != 0 {
		b.WriteString(";53")
	}
	writeColor(b, s.FG, 30, 38)
	writeColor(b, s.BG, 40, 48)
	if s.UL.Kind == ColorPalette {
		b.WriteString(";58:5:" + strconv.Itoa(int(s.UL.V)))
	} else if s.UL.Kind == ColorRGB {
		b.WriteString(";58:2::" + strconv.Itoa(int(s.UL.V>>16&0xff)) + ":" + strconv.Itoa(int(s.UL.V>>8&0xff)) + ":" + strconv.Itoa(int(s.UL.V&0xff)))
	}
	b.WriteByte('m')
	r.cur = s
	r.curValid = true
}

func writeColor(b *bytes.Buffer, c Color, base, ext int) {
	switch c.Kind {
	case ColorPalette:
		if c.V < 8 {
			b.WriteString(";" + strconv.Itoa(base+int(c.V)))
		} else if c.V < 16 {
			b.WriteString(";" + strconv.Itoa(base+60+int(c.V)-8))
		} else {
			b.WriteString(";" + strconv.Itoa(ext) + ";5;" + strconv.Itoa(int(c.V)))
		}
	case ColorRGB:
		b.WriteString(";" + strconv.Itoa(ext) + ";2;" + strconv.Itoa(int(c.V>>16&0xff)) + ";" + strconv.Itoa(int(c.V>>8&0xff)) + ";" + strconv.Itoa(int(c.V&0xff)))
	}
}
