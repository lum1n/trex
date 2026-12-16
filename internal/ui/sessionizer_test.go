package ui

import (
	"testing"

	"trex/internal/rexapi"
)

func TestProjectRoots(t *testing.T) {
	t.Setenv("TREX_PROJECTS", "")
	if r := projectRoots(); len(r) != 1 || r[0] != "~/repos" {
		t.Fatalf("default roots: %v", r)
	}
	t.Setenv("TREX_PROJECTS", "~/src: /work ::")
	if r := projectRoots(); len(r) != 2 || r[0] != "~/src" || r[1] != "/work" {
		t.Fatalf("roots: %q", r)
	}
}

func TestAddDir(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	sw := &switcher{}
	for _, d := range []string{"/home/u/repos/trex", "/home/u/repos/trex/", "/home/u", "/", "rel", ""} {
		sw.addDir(d)
	}
	if len(sw.dirs) != 1 || sw.dirs[0].name != "trex" || sw.dirs[0].path != "/home/u/repos/trex" {
		t.Fatalf("dirs: %+v", sw.dirs)
	}
}

func TestFilterDirs(t *testing.T) {
	sw := &switcher{}
	for _, d := range []string{"/r/api", "/r/trex", "/r/textual", "/r/web"} {
		sw.addDir(d)
	}
	h := &swHost{key: "local", local: true, current: true}
	sw.hosts = []*swHost{h}
	sw.byHost = map[string][]*swSession{}
	for _, n := range []string{"work", "tools", "notes"} {
		sw.byHost[h.key] = append(sw.byHost[h.key], &swSession{info: rexapi.SessionInfo{SessionID: n, Label: n}, host: h})
	}
	sw.rebuild()

	// No query: sessions only.
	sw.filter()
	if len(sw.rows) != 3 {
		t.Fatalf("empty query rows: %d", len(sw.rows))
	}

	// Few sessions match: directories follow them, then "new session".
	sw.query = []rune("te")
	sw.filter()
	var dirs []string
	for _, r := range sw.rows {
		if r.dir != nil {
			dirs = append(dirs, r.dir.name)
		}
	}
	if len(dirs) != 2 || dirs[0] != "textual" && dirs[0] != "trex" {
		t.Fatalf("dirs for te: %v", dirs)
	}
	if last := sw.rows[len(sw.rows)-1]; last.kind != rowNew {
		t.Fatal("new session row should come last")
	}

	// Many sessions match: no directories.
	sw.query = []rune("o")
	sw.filter()
	for _, r := range sw.rows {
		if r.dir != nil {
			t.Fatalf("directory listed with %d sessions matching", len(sw.sessions))
		}
	}

	// The selection survives directories arriving.
	sw.query = []rune("w")
	sw.filter()
	for i, r := range sw.rows {
		if r.dir != nil && r.dir.name == "web" {
			sw.sel = i
		}
	}
	key := sw.rowKey()
	sw.addDir("/r/aw")
	sw.filter()
	sw.selectKey(key)
	if d := sw.rows[sw.sel].dir; d == nil || d.name != "web" {
		t.Fatalf("selection moved to %+v", sw.rows[sw.sel])
	}

	// With other hosts, directories stay under the current one.
	other := &swHost{key: "studio", label: "studio"}
	sw.hosts = append(sw.hosts, other)
	sw.query = []rune("we")
	sw.filter()
	for _, r := range sw.rows {
		if r.kind == rowDir && r.host != h {
			t.Fatalf("directory under %q", r.host.key)
		}
	}
}
