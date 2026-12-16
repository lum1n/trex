package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"trex/internal/layout"
	"trex/internal/rexapi"
	"trex/internal/screen"
)

// The switcher doubles as a sessionizer: when the filter matches few
// sessions it also lists directories, and ↵ on one makes a session named
// after it that starts there, or switches to the session of that name.

// fewSessions is how many matching sessions bring in directories.
const fewSessions = 3

// maxDirRows caps the directories listed under the sessions.
const maxDirRows = 50

// swDir is a directory the sessionizer offers.
type swDir struct {
	path string // absolute
	name string // its last part, the session's name
}

// projectRoots are the directories whose subdirectories are offered:
// TREX_PROJECTS, a list separated like PATH, or ~/repos.
func projectRoots() []string {
	v := os.Getenv("TREX_PROJECTS")
	if strings.TrimSpace(v) == "" {
		return []string{"~/repos"}
	}
	var out []string
	for _, r := range filepath.SplitList(v) {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	return out
}

// addDir offers a directory, once. Home and / make poor sessions.
func (sw *switcher) addDir(dir string) bool {
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	dir = filepath.Clean(dir)
	if dir == "/" {
		return false
	}
	if home, err := os.UserHomeDir(); err == nil && dir == filepath.Clean(home) {
		return false
	}
	for _, d := range sw.dirs {
		if d.path == dir {
			return false
		}
	}
	sw.dirs = append(sw.dirs, swDir{path: dir, name: filepath.Base(dir)})
	return true
}

// dirsChanged refilters after directories arrive, keeping the selection.
func (sw *switcher) dirsChanged(a *App) {
	if a.overlay != sw {
		return
	}
	key := sw.rowKey()
	sw.filter()
	sw.selectKey(key)
	a.needDraw = true
}

func (sw *switcher) rowKey() string {
	if sw.sel >= len(sw.rows) {
		return ""
	}
	r := sw.rows[sw.sel]
	switch r.kind {
	case rowSession:
		return "s:" + r.host.key + ":" + r.s.info.SessionID
	case rowDir:
		return "d:" + r.dir.path
	case rowNew:
		return "n:" + r.host.key
	}
	return ""
}

func (sw *switcher) selectKey(key string) {
	for i := range sw.rows {
		old := sw.sel
		sw.sel = i
		if sw.rowKey() == key {
			return
		}
		sw.sel = old
	}
}

// loadDirs gathers the sessionizer's directories: the cwds of the panes
// TRex knows, then the subdirectories of the project roots, read with
// list_dir through the focused pane.
func (a *App) loadDirs(sw *switcher) {
	for _, id := range a.view.BlockIDs() {
		if bi := a.blocks[id]; bi != nil {
			sw.addDir(bi.cwd)
		}
	}
	for _, bi := range a.blocks {
		sw.addDir(bi.cwd)
	}
	a.readCwds(sw, a.sessionID, a.view)
	block := a.focusedBlock()
	if block == "" {
		return
	}
	for _, root := range projectRoots() {
		p := a.sess("block_id", block, "args", map[string]any{"path": root})
		a.call("com.superlogical.terminal.list_dir", p, func(raw json.RawMessage, err error) {
			if err != nil {
				logf("list_dir %s: %v", root, err)
				return
			}
			var r struct {
				Path    string `json:"path"`
				Status  string `json:"status"`
				Entries []struct {
					Name string `json:"name"`
				} `json:"entries"`
			}
			json.Unmarshal(raw, &r)
			if r.Status != "ok" {
				return
			}
			for _, e := range r.Entries {
				if !strings.HasPrefix(e.Name, ".") {
					sw.addDir(filepath.Join(r.Path, e.Name))
				}
			}
			sw.dirsChanged(a)
		})
	}
}

// readCwds asks each terminal pane of a session where it is, for panes
// whose cwd TRex hasn't heard yet.
func (a *App) readCwds(sw *switcher, session string, view *rexapi.View) {
	if view == nil {
		return
	}
	for _, w := range view.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if b.CreatorName != "" && b.CreatorName != "com.superlogical.terminal" {
					continue
				}
				if bi := a.blocks[b.BlockID]; bi != nil && bi.cwd != "" {
					continue
				}
				block := b.BlockID
				p := map[string]any{"session_id": session, "block_id": block}
				a.call("com.superlogical.terminal.process", p, func(raw json.RawMessage, err error) {
					if err != nil {
						return
					}
					var r struct {
						Foreground *procInfo `json:"foreground"`
					}
					json.Unmarshal(raw, &r)
					if r.Foreground == nil || r.Foreground.Cwd == "" {
						return
					}
					a.info(block).cwd = r.Foreground.Cwd
					if sw.addDir(r.Foreground.Cwd) {
						sw.dirsChanged(a)
					}
				})
			}
		}
	}
}

// filterDirs matches the query against directory names, best first.
func (sw *switcher) filterDirs() []swRow {
	var rows []swRow
	for i := range sw.dirs {
		d := &sw.dirs[i]
		m, score, ok := fuzzy(sw.query, d.name)
		if !ok {
			continue
		}
		rows = append(rows, swRow{kind: rowDir, dir: d, matches: m, score: score})
	}
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].score > rows[j-1].score; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
	if len(rows) > maxDirRows {
		rows = rows[:maxDirRows]
	}
	return rows
}

// openDir switches to the session on the current host named after d, or
// makes one there that starts in d.
func (sw *switcher) openDir(a *App, d swDir) {
	sessions := sw.byHost[a.hostKey]
	sw.close(a)
	if !sw.loaded {
		sessions = nil
		for _, s := range a.sessions() {
			sessions = append(sessions, &swSession{info: s, current: s.SessionID == a.sessionID})
		}
	}
	for _, s := range sessions {
		if s.info.Label == d.name {
			if !s.current {
				a.switchSession(s.info.SessionID)
			}
			return
		}
	}
	a.newSessionIn(d.name, d.path)
}

// drawDir draws a directory row: its name, with the letters that matched
// lit up, and where it is in quiet text.
func (sw *switcher) drawDir(g *screen.Grid, r layout.Rect, row swRow, base screen.Style) {
	x := g.Text(r.X+2, r.Y, r.X+r.W, "› ", styleHint)
	matched := map[int]bool{}
	for _, m := range row.matches {
		matched[m] = true
	}
	end := r.X + r.W
	for ci, ch := range []rune(row.dir.name) {
		st := base
		if matched[ci] {
			st = styleAccentB
		}
		nx := g.Text(x, r.Y, end, string(ch), st)
		if nx == x {
			return
		}
		x = nx
	}
	if room := end - x - 2; room >= 6 {
		parent := shortPath(filepath.Dir(row.dir.path), room)
		g.Text(end-screen.StringWidth(parent), r.Y, end, parent, styleHint)
	}
}
