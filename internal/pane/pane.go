// Package pane mirrors one Rex terminal block: it reads the block's data
// stream into a local libghostty terminal and draws it into a screen grid.
package pane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.mitchellh.com/libghostty"

	"trex/internal/rexapi"
	"trex/internal/rexdata"
	"trex/internal/screen"
)

func init() {
	screen.RuneWidth = func(r rune) int {
		if r < 0x20 || r == 0x7f {
			return 0
		}
		return int(libghostty.UnicodeCodepointWidth(uint32(r)))
	}
}

// Logf, if set, receives debug lines.
var Logf = func(format string, args ...any) {}

// Pane is one mirrored terminal.
type Pane struct {
	Session, Block string

	api    *rexapi.Client
	notify func()
	cancel context.CancelFunc
	done   chan struct{}

	mu       sync.Mutex
	term     *libghostty.Terminal
	rs       *libghostty.RenderState
	ri       *libghostty.RenderStateRowIterator
	rc       *libghostty.RenderStateRowCells
	cache    *screen.Grid
	cursor   screen.Cursor
	exited   *int
	err      error
	ready    bool
	owner    string
	stream   *rexdata.Stream
	gbuf     []uint32
	scrolled bool
}

// Start begins mirroring a block. notify is called (from any goroutine)
// whenever the pane has something new to draw.
func Start(api *rexapi.Client, session, block string, notify func()) *Pane {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Pane{Session: session, Block: block, api: api, notify: notify, cancel: cancel, done: make(chan struct{})}
	go p.run(ctx)
	return p
}

// Close stops the mirror and ends the stream.
func (p *Pane) Close() {
	p.cancel()
	p.mu.Lock()
	if p.stream != nil {
		p.stream.Close()
	}
	p.mu.Unlock()
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	p.freeTerm()
}

func (p *Pane) freeTerm() {
	if p.rc != nil {
		p.rc.Close()
		p.rc = nil
	}
	if p.ri != nil {
		p.ri.Close()
		p.ri = nil
	}
	if p.rs != nil {
		p.rs.Close()
		p.rs = nil
	}
	if p.term != nil {
		p.term.Close()
		p.term = nil
	}
}

func (p *Pane) setErr(err error) {
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
	p.notify()
}

func (p *Pane) run(ctx context.Context) {
	defer close(p.done)
	backoff := 200 * time.Millisecond
	for ctx.Err() == nil {
		err := p.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errBlockClosed) {
			p.setErr(err)
			return
		}
		if err != nil {
			p.setErr(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

var errBlockClosed = errors.New("block closed")

// session opens a fresh stream (new ticket, HELLO), then reads it,
// resuming across dropped connections until the stream is over.
func (p *Pane) session(ctx context.Context) error {
	var tk struct {
		Ticket string `json:"ticket"`
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := p.api.Call(cctx, "data.connect", map[string]any{
		"session_id": p.Session, "block_id": p.Block,
		"data_ref_id": "terminal", "subprotocol": rexapi.DataSubprotocol,
	}, &tk)
	cancel()
	if err != nil {
		if rexapi.IsCode(err, "not_found") {
			return errBlockClosed
		}
		return fmt.Errorf("data.connect: %w", err)
	}
	st, err := rexdata.Open(ctx, p.api.Server, tk.Ticket)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.stream = st
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		if p.stream == st {
			p.stream = nil
		}
		p.mu.Unlock()
	}()

	// The stream starts with a Ghostty snapshot. Feed the decoder straight
	// from the stream and keep what it reads, so the bytes after the
	// snapshot's end are not lost.
	cr := &chunkReader{ctx: ctx, s: st}
	dec, err := libghostty.NewSnapshotDecoder(cr)
	if err != nil {
		return err
	}
	term, err := dec.Decode()
	if err != nil {
		dec.Close()
		if cr.err != nil {
			return cr.err
		}
		return fmt.Errorf("decode snapshot: %w", err)
	}
	off, _ := dec.SourceOffset()
	dec.Close()
	rest := append([]byte(nil), cr.rec[off:]...)
	rest = append(rest, cr.cur...)
	cr.rec = nil

	rs, err := libghostty.NewRenderState()
	if err != nil {
		term.Close()
		return err
	}
	ri, _ := libghostty.NewRenderStateRowIterator()
	rc, _ := libghostty.NewRenderStateRowCells()

	p.mu.Lock()
	p.freeTerm()
	p.term, p.rs, p.ri, p.rc = term, rs, ri, rc
	p.cache = nil
	p.ready = true
	p.err = nil
	p.exited = nil
	p.scrolled = false
	p.mu.Unlock()

	sp := rexdata.NewSplitter(st.Nonce, func(b []byte) { p.term.VTWrite(b) }, p.message)
	p.mu.Lock()
	sp.Write(rest)
	p.mu.Unlock()
	p.notify()

	for {
		chunk, err := st.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if rexdata.Status(err) == 4000 {
				return errBlockClosed
			}
			if rexdata.Closed(err) {
				return err
			}
			// Dropped: resume where we left off.
			Logf("pane %s: stream dropped (%v); resuming at byte %d", p.Block, err, st.Received)
			if rerr := p.resume(ctx, st); rerr != nil {
				Logf("pane %s: resume failed: %v; starting over", p.Block, rerr)
				return rerr
			}
			Logf("pane %s: resumed", p.Block)
			continue
		}
		p.mu.Lock()
		sp.Write(chunk)
		p.mu.Unlock()
		p.notify()
	}
}

func (p *Pane) resume(ctx context.Context, st *rexdata.Stream) error {
	delay := 100 * time.Millisecond
	for i := 0; i < 8; i++ {
		err := st.Resume(ctx)
		if err == nil {
			return nil
		}
		var rej *rexdata.RejectError
		if errors.As(err, &rej) {
			return err // start over with a new ticket
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2
	}
	return errors.New("could not resume data stream")
}

// message handles a Rex message. Called with p.mu held.
func (p *Pane) message(m rexdata.Message) {
	switch m.Type {
	case "resize":
		if m.Cols > 0 && m.Rows > 0 && p.term != nil {
			cw, ch := m.CellWidthPx, m.CellHeightPx
			if cw <= 0 {
				cw = 8
			}
			if ch <= 0 {
				ch = 16
			}
			p.term.Resize(uint16(m.Cols), uint16(m.Rows), uint32(cw), uint32(ch))
			p.cache = nil
		}
		if m.Owner != nil {
			p.owner = *m.Owner
		} else {
			p.owner = ""
		}
	case "child_exited":
		code := 0
		if m.ExitCode != nil {
			code = *m.ExitCode
		}
		p.exited = &code
	}
}

type chunkReader struct {
	ctx context.Context
	s   *rexdata.Stream
	rec []byte
	cur []byte
	err error
}

func (r *chunkReader) Read(b []byte) (int, error) {
	if len(r.cur) == 0 {
		c, err := r.s.Read(r.ctx)
		if err != nil {
			r.err = err
			return 0, err
		}
		r.cur = c
	}
	n := copy(b, r.cur)
	r.rec = append(r.rec, r.cur[:n]...)
	r.cur = r.cur[n:]
	return n, nil
}

// Status describes the pane for drawing when it has no screen yet.
func (p *Pane) Status() (ready bool, exited *int, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ready, p.exited, p.err
}

// Size is the mirrored terminal's size.
func (p *Pane) Size() (cols, rows int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return 0, 0
	}
	c, _ := p.term.Cols()
	r, _ := p.term.Rows()
	return int(c), int(r)
}

// Title is the terminal's title.
func (p *Pane) Title() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return ""
	}
	t, _ := p.term.Title()
	return t
}

// With runs fn with the terminal locked. term is nil before the snapshot.
func (p *Pane) With(fn func(t *libghostty.Terminal)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn(p.term)
	p.cache = nil
}

// Draw copies the pane into dst at (x, y), clipped to w x h, and returns
// where its cursor is in dst coordinates.
func (p *Pane) Draw(dst *screen.Grid, x, y, w, h int) screen.Cursor {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return screen.Cursor{}
	}
	p.refresh()
	return p.drawFrom(dst, x, y, w, h, 0)
}

// DrawTail is Draw for a box smaller than the pane, as in a preview: it
// shows the rows where the action is, ending at the cursor or the last
// line with text, rather than the top rows. Full-screen programs show
// from the top.
func (p *Pane) DrawTail(dst *screen.Grid, x, y, w, h int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return
	}
	p.refresh()
	g := p.cache
	top := 0
	if s, err := p.term.ActiveScreen(); err != nil || s != libghostty.ScreenAlternate {
		bottom := 0
		if p.cursor.Visible {
			bottom = p.cursor.Y + 1
		}
		for yy := g.H - 1; yy >= bottom; yy-- {
			if !blankRow(g, yy) {
				bottom = yy + 1
				break
			}
		}
		top = max(0, bottom-h)
	}
	p.drawFrom(dst, x, y, w, h, top)
}

func blankRow(g *screen.Grid, y int) bool {
	for x := 0; x < g.W; x++ {
		c := g.Cells[y*g.W+x]
		if c.Text != "" && c.Text != " " || !c.Style.BG.IsDefault() {
			return false
		}
	}
	return true
}

// drawFrom copies cache rows top.. into dst. Called with p.mu held.
func (p *Pane) drawFrom(dst *screen.Grid, x, y, w, h, top int) screen.Cursor {
	g := p.cache
	for yy := 0; yy < h && top+yy < g.H; yy++ {
		for xx := 0; xx < w && xx < g.W; xx++ {
			c := g.Cells[(top+yy)*g.W+xx]
			if c.Width == 0 {
				if xx == 0 {
					dst.Set(x, y+yy, screen.Cell{Width: 1, Style: c.Style})
				}
				continue
			}
			if c.Width == 2 && xx+1 >= w {
				c = screen.Cell{Width: 1, Style: c.Style}
			}
			dst.Set(x+xx, y+yy, c)
		}
	}
	cur := p.cursor
	cur.Y -= top
	if cur.Visible && (cur.X >= w || cur.Y >= h || cur.Y < 0) {
		cur.Visible = false
	}
	cur.X += x
	cur.Y += y
	return cur
}

// refresh brings the cell cache up to date. Called with p.mu held.
func (p *Pane) refresh() {
	if err := p.rs.Update(p.term); err != nil {
		return
	}
	cols, _ := p.rs.Cols()
	rows, _ := p.rs.Rows()
	dirty, _ := p.rs.Dirty()
	full := p.cache == nil || p.cache.W != int(cols) || p.cache.H != int(rows) || dirty == libghostty.RenderStateDirtyFull
	if p.cache == nil || p.cache.W != int(cols) || p.cache.H != int(rows) {
		p.cache = screen.NewGrid(int(cols), int(rows))
	}
	if dirty == libghostty.RenderStateDirtyFalse && !full {
		return
	}
	if err := p.rs.RowIterator(p.ri); err != nil {
		return
	}
	y := 0
	for p.ri.Next() {
		if y >= p.cache.H {
			break
		}
		rowDirty, _ := p.ri.Dirty()
		if full || rowDirty {
			p.readRow(y)
			p.ri.SetDirty(false)
		}
		y++
	}
	p.rs.SetDirty(libghostty.RenderStateDirtyFalse)

	cur, err := p.rs.Cursor()
	p.cursor = screen.Cursor{}
	if err == nil && cur.Visible && cur.ViewportHasValue {
		p.cursor = screen.Cursor{Visible: true, X: int(cur.ViewportX), Y: int(cur.ViewportY), Shape: cursorShape(cur.VisualStyle, cur.Blinking)}
	}
}

func cursorShape(s libghostty.CursorStyle, blink bool) int {
	n := 2
	switch s {
	case libghostty.CursorStyleBar:
		n = 6
	case libghostty.CursorStyleUnderline:
		n = 4
	}
	if blink {
		n--
	}
	return n
}

func (p *Pane) readRow(y int) {
	if err := p.ri.Cells(p.rc); err != nil {
		return
	}
	row := p.cache.Cells[y*p.cache.W : (y+1)*p.cache.W]
	x := 0
	for p.rc.Next() {
		if x >= len(row) {
			break
		}
		var c screen.Cell
		c.Width = 1
		// A cell erased while a background color was set (EL, ED, ECH,
		// scrolling: background color erase) holds only that color, no
		// text and no style. Neovim and most TUIs paint their background
		// that way.
		var eraseBG screen.Color
		if raw, err := p.rc.Raw(); err == nil {
			if w, err := raw.Wide(); err == nil {
				switch w {
				case libghostty.CellWideWide:
					c.Width = 2
				case libghostty.CellWideSpacerTail:
					c.Width = 0
				}
			}
			eraseBG = bgOnly(raw)
		}
		if c.Width != 0 {
			gs, _ := p.rc.GraphemesInto(p.gbuf[:0])
			p.gbuf = gs
			if len(gs) > 0 {
				rs := make([]rune, len(gs))
				for i, cp := range gs {
					rs[i] = rune(cp)
				}
				c.Text = string(rs)
			}
		}
		if st, err := p.rc.Style(); err == nil && !st.IsDefault() {
			c.Style = convertStyle(st)
		}
		if !eraseBG.IsDefault() {
			c.Style.BG = eraseBG
		}
		if sel, _ := p.rc.Selected(); sel {
			c.Style.Attrs ^= screen.Inverse
		}
		row[x] = c
		x++
	}
	for ; x < len(row); x++ {
		row[x] = screen.Blank
	}
}

// bgOnly returns the color of a cell that holds only a background color,
// and the default color for any other cell.
func bgOnly(raw *libghostty.Cell) screen.Color {
	tag, err := raw.ContentTag()
	if err != nil {
		return screen.Color{}
	}
	switch tag {
	case libghostty.CellContentBgColorPalette:
		if i, err := raw.ColorPalette(); err == nil {
			return screen.Palette(i)
		}
	case libghostty.CellContentBgColorRGB:
		if c, err := raw.ColorRGB(); err == nil {
			return screen.RGB(c.R, c.G, c.B)
		}
	}
	return screen.Color{}
}

func convertColor(c libghostty.StyleColor) screen.Color {
	switch c.Tag {
	case libghostty.StyleColorPalette:
		return screen.Palette(c.Palette)
	case libghostty.StyleColorRGB:
		return screen.RGB(c.RGB.R, c.RGB.G, c.RGB.B)
	}
	return screen.Color{}
}

func convertStyle(s *libghostty.Style) screen.Style {
	var o screen.Style
	o.FG = convertColor(s.FgColor())
	o.BG = convertColor(s.BgColor())
	o.UL = convertColor(s.UnderlineColor())
	if s.Bold() {
		o.Attrs |= screen.Bold
	}
	if s.Faint() {
		o.Attrs |= screen.Faint
	}
	if s.Italic() {
		o.Attrs |= screen.Italic
	}
	if s.Blink() {
		o.Attrs |= screen.Blink
	}
	if s.Inverse() {
		o.Attrs |= screen.Inverse
	}
	if s.Invisible() {
		o.Attrs |= screen.Invisible
	}
	if s.Strikethrough() {
		o.Attrs |= screen.Strike
	}
	if s.Overline() {
		o.Attrs |= screen.Overline
	}
	switch s.Underline() {
	case libghostty.UnderlineSingle:
		o.Underline = 1
	case libghostty.UnderlineDouble:
		o.Underline = 2
	case libghostty.UnderlineCurly:
		o.Underline = 3
	case libghostty.UnderlineDotted:
		o.Underline = 4
	case libghostty.UnderlineDashed:
		o.Underline = 5
	}
	return o
}

// Text is the visible screen as plain text, for tests and debugging.
func (p *Pane) Text() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return ""
	}
	f, err := libghostty.NewFormatter(p.term,
		libghostty.WithFormatterFormat(libghostty.FormatterFormatPlain),
		libghostty.WithFormatterTrim(true))
	if err != nil {
		return ""
	}
	defer f.Close()
	s, _ := f.FormatString()
	return s
}

// Scroll moves the viewport by delta rows (negative is up, into history).
func (p *Pane) Scroll(delta int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return
	}
	p.term.ScrollViewportDelta(delta)
	p.cache = nil
}

// ScrollBottom returns the viewport to the live screen.
func (p *Pane) ScrollBottom() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return
	}
	if active, _ := p.term.ViewportActive(); !active {
		p.term.ScrollViewportBottom()
		p.cache = nil
	}
}

// ScrollTop moves the viewport to the oldest history.
func (p *Pane) ScrollTop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return
	}
	p.term.ScrollViewportTop()
	p.cache = nil
}

// Scrollbar reports the scrollable rows, where the viewport is, and its height.
func (p *Pane) Scrollbar() (total, offset, length int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return 0, 0, 0
	}
	sb, err := p.term.Scrollbar()
	if err != nil {
		return 0, 0, 0
	}
	return int(sb.Total), int(sb.Offset), int(sb.Len)
}

// AltScreen reports whether a full-screen program is using the alternate screen.
func (p *Pane) AltScreen() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return false
	}
	s, err := p.term.ActiveScreen()
	return err == nil && s == libghostty.ScreenAlternate
}

// RowText is the text of viewport row y.
func (p *Pane) RowText(y int) []rune {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return nil
	}
	p.refresh()
	if y < 0 || y >= p.cache.H {
		return nil
	}
	var out []rune
	for x := 0; x < p.cache.W; x++ {
		c := p.cache.Cells[y*p.cache.W+x]
		switch {
		case c.Width == 0:
			out = append(out, 0) // keeps columns aligned with runes
		case c.Text == "":
			out = append(out, ' ')
		default:
			out = append(out, []rune(c.Text)[0])
		}
	}
	return out
}

// screenRef turns a viewport point into a screen-row point.
func (p *Pane) screenRow(x, y int) (libghostty.Point, bool) {
	ref, err := p.term.GridRef(libghostty.Point{Tag: libghostty.PointTagViewport, X: uint16(x), Y: uint32(y)})
	if err != nil {
		return libghostty.Point{}, false
	}
	pt, err := p.term.PointFromGridRef(ref, libghostty.PointTagScreen)
	return pt, err == nil
}

// ScreenRow is the screen-wide row (history included) of viewport row y.
func (p *Pane) ScreenRow(y int) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return 0, false
	}
	pt, ok := p.screenRow(0, y)
	return int(pt.Y), ok
}

// Select sets the selection between two screen points (history included)
// and returns its text. rect selects a block.
func (p *Pane) Select(x0, y0, x1, y1 int, rect bool) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return ""
	}
	r0, err0 := p.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: uint16(x0), Y: uint32(y0)})
	r1, err1 := p.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: uint16(x1), Y: uint32(y1)})
	if err0 != nil || err1 != nil {
		return ""
	}
	sel := &libghostty.Selection{Start: *r0, End: *r1, Rectangle: rect}
	p.term.SetSelection(sel)
	p.cache = nil
	cur, err := p.term.Selection()
	if err != nil || cur == nil {
		return ""
	}
	f, err := libghostty.NewFormatter(p.term,
		libghostty.WithFormatterFormat(libghostty.FormatterFormatPlain),
		libghostty.WithFormatterTrim(true),
		libghostty.WithFormatterUnwrap(true),
		libghostty.WithFormatterSelection(cur))
	if err != nil {
		return ""
	}
	defer f.Close()
	s, _ := f.FormatString()
	return s
}

// ClearSelection removes the selection.
func (p *Pane) ClearSelection() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return
	}
	p.term.SetSelection(nil)
	p.cache = nil
}

// Lines is every row of the screen, history first, for searching.
func (p *Pane) Lines() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return nil
	}
	sel, err := p.term.SelectAll()
	if err != nil || sel == nil {
		return nil
	}
	f, err := libghostty.NewFormatter(p.term,
		libghostty.WithFormatterFormat(libghostty.FormatterFormatPlain),
		libghostty.WithFormatterSelection(sel))
	if err != nil {
		return nil
	}
	defer f.Close()
	s, _ := f.FormatString()
	return strings.Split(s, "\n")
}

// ScrollToRow scrolls so screen row y is in view, and returns its viewport row.
func (p *Pane) ScrollToRow(y int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return 0
	}
	rows, _ := p.term.Rows()
	top := y - int(rows)/2
	if top < 0 {
		top = 0
	}
	p.term.ScrollViewportRow(uint(top))
	p.cache = nil
	pt, ok := p.screenRow(0, 0)
	if !ok {
		return 0
	}
	return y - int(pt.Y)
}

// MouseTracking reports whether the program asked for mouse events.
func (p *Pane) MouseTracking() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return false
	}
	on, _ := p.term.MouseTracking()
	return on
}

// MouseEvent is a mouse event in pane cells, for EncodeMouse.
type MouseEvent struct {
	X, Y    int
	Button  int // 0 left, 1 middle, 2 right, 3 none; 4/5 wheel up/down
	Action  int // 0 press, 1 release, 2 motion
	Shift   bool
	Alt     bool
	Ctrl    bool
	Pressed bool // any button held (for motion)
}

// EncodeMouse turns a mouse event into the bytes the program asked for,
// or nil if it doesn't want this one.
func (p *Pane) EncodeMouse(m MouseEvent) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return nil
	}
	enc, err := libghostty.NewMouseEncoder()
	if err != nil {
		return nil
	}
	defer enc.Close()
	enc.SetFromTerminal(p.term)
	cols, _ := p.term.Cols()
	rows, _ := p.term.Rows()
	enc.SetSize(libghostty.MouseEncoderSize{ScreenWidth: uint32(cols), ScreenHeight: uint32(rows), CellWidth: 1, CellHeight: 1})
	enc.SetAnyButtonPressed(m.Pressed)
	ev, err := libghostty.NewMouseEvent()
	if err != nil {
		return nil
	}
	defer ev.Close()
	switch m.Action {
	case 1:
		ev.SetAction(libghostty.MouseActionRelease)
	case 2:
		ev.SetAction(libghostty.MouseActionMotion)
	default:
		ev.SetAction(libghostty.MouseActionPress)
	}
	switch m.Button {
	case 0:
		ev.SetButton(libghostty.MouseButtonLeft)
	case 1:
		ev.SetButton(libghostty.MouseButtonMiddle)
	case 2:
		ev.SetButton(libghostty.MouseButtonRight)
	case 4:
		ev.SetButton(libghostty.MouseButtonFour)
	case 5:
		ev.SetButton(libghostty.MouseButtonFive)
	default:
		ev.ClearButton()
	}
	var mods libghostty.Mods
	if m.Shift {
		mods |= libghostty.ModShift
	}
	if m.Alt {
		mods |= libghostty.ModAlt
	}
	if m.Ctrl {
		mods |= libghostty.ModCtrl
	}
	ev.SetMods(mods)
	ev.SetPosition(libghostty.MousePosition{X: float32(m.X) + 0.5, Y: float32(m.Y) + 0.5})
	b, err := enc.Encode(ev)
	if err != nil {
		return nil
	}
	return b
}

// KeyEvent is a key press for EncodeKey. Code is Rex's physical key name
// (key_a, arrow_up), which libghostty spells the same way; the mods are
// input.Mods bits (shift 1, ctrl 2, alt 4, super 8).
type KeyEvent struct {
	Code      string
	Mods      uint8
	Consumed  uint8
	Text      string
	Unshifted rune
	Repeat    bool
}

func ghosttyMods(m uint8) libghostty.Mods {
	var out libghostty.Mods
	if m&1 != 0 {
		out |= libghostty.ModShift
	}
	if m&2 != 0 {
		out |= libghostty.ModCtrl
	}
	if m&4 != 0 {
		out |= libghostty.ModAlt
	}
	if m&8 != 0 {
		out |= libghostty.ModSuper
	}
	return out
}

// EncodeKey turns a key press into the bytes this pane's program expects,
// honoring its modes (application cursor keys, the kitty keyboard
// protocol), or nil if the key types nothing.
func (p *Pane) EncodeKey(k KeyEvent) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		return nil
	}
	enc, err := libghostty.NewKeyEncoder()
	if err != nil {
		return nil
	}
	defer enc.Close()
	enc.SetFromTerminal(p.term)
	ev, err := libghostty.NewKeyEvent()
	if err != nil {
		return nil
	}
	defer ev.Close()
	if k.Repeat {
		ev.SetAction(libghostty.KeyActionRepeat)
	} else {
		ev.SetAction(libghostty.KeyActionPress)
	}
	key, err := libghostty.ParseKey(k.Code)
	if err != nil {
		key = libghostty.KeyUnidentified
	}
	ev.SetKey(key)
	ev.SetMods(ghosttyMods(k.Mods))
	ev.SetConsumedMods(ghosttyMods(k.Consumed))
	if k.Text != "" {
		ev.SetUTF8(k.Text)
	}
	if k.Unshifted != 0 {
		ev.SetUnshiftedCodepoint(k.Unshifted)
	}
	b, err := enc.Encode(ev)
	if err != nil {
		return nil
	}
	return b
}

// EncodePaste turns pasted text into the bytes to write to this pane:
// bracketed if its program asked for bracketed paste, with unsafe control
// bytes made harmless.
func (p *Pane) EncodePaste(text string) []byte {
	p.mu.Lock()
	bracketed := false
	if p.term != nil {
		bracketed, _ = p.term.Mode(libghostty.ModeBracketedPaste)
	}
	p.mu.Unlock()
	b, err := libghostty.PasteEncode([]byte(text), bracketed)
	if err != nil {
		return nil
	}
	return b
}
