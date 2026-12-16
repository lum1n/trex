package ui

import (
	"os"
	"testing"
	"trex/internal/actions"
	"trex/internal/rexapi"
)

func TestFuzzy(t *testing.T) {
	m, _, ok := fuzzy([]rune("fr"), "frontend")
	if !ok || len(m) != 2 || m[0] != 0 || m[1] != 1 {
		t.Fatalf("fr in frontend: %v %v", m, ok)
	}
	if _, _, ok := fuzzy([]rune("xz"), "frontend"); ok {
		t.Fatal("xz matched frontend")
	}
	_, word, _ := fuzzy([]rune("as"), "api-server")
	_, mid, _ := fuzzy([]rune("as"), "pastes")
	if word <= mid {
		t.Fatalf("word-start match should score higher: %d vs %d", word, mid)
	}
}

func TestParseColor(t *testing.T) {
	for in, want := range map[string]string{
		"rgb:1e1e/2020/3030":       "#1e2030",
		"rgb:ff/00/80":             "#ff0080",
		"rgb:f/0/8":                "#ff0088",
		"rgba:ffff/ffff/ffff/ffff": "#ffffff",
	} {
		if got, ok := parseColor(in); !ok || got != want {
			t.Errorf("parseColor(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	if _, ok := parseColor("nonsense"); ok {
		t.Error("parsed nonsense")
	}
}

func TestShortPath(t *testing.T) {
	home, _ := os.UserHomeDir()
	if got := shortPath(home+"/repos/trex", 40); got != "~/repos/trex" {
		t.Fatalf("got %q", got)
	}
	if got := shortPath("/a/very/long/path/to/some/deep/directory", 20); len([]rune(got)) > 20 || got[:3] != "…" {
		t.Fatalf("got %q", got)
	}
}

func TestProcLabel(t *testing.T) {
	for _, c := range []struct {
		p    procInfo
		want string
	}{
		{procInfo{Argv0: "-zsh", Name: "zsh"}, "zsh"},
		{procInfo{Script: "/usr/bin/http-server.js", Argv0: "node"}, "http-server.js"},
		{procInfo{Argv0: "/usr/bin/sleep"}, "sleep"},
		{procInfo{Name: "python3"}, "python3"},
	} {
		if got := c.p.label(); got != c.want {
			t.Errorf("%+v: got %q want %q", c.p, got, c.want)
		}
	}
}

func TestRowLine(t *testing.T) {
	// "日" is two columns wide: RowText gives its tail as a 0 rune.
	line, cols := rowLine([]rune{'日', 0, ' ', 'a', '.', 'g', 'o'})
	if line != "日 a.go" {
		t.Fatalf("line %q", line)
	}
	want := []int{0, 2, 3, 4, 5, 6, 7}
	if len(cols) != len(want) {
		t.Fatalf("cols %v", cols)
	}
	for i := range want {
		if cols[i] != want[i] {
			t.Fatalf("cols %v, want %v", cols, want)
		}
	}
}

func TestWindowName(t *testing.T) {
	home, _ := os.UserHomeDir()
	a := &App{blocks: map[string]*blockInfo{}, procNames: map[string]string{}}
	w := rexapi.Window{Label: "Window 89abcdef", FocusedBlockID: "b"}
	a.procNames["b"] = "nvim"
	a.blocks["b"] = &blockInfo{cwd: home + "/repos/trex"}
	if got := a.windowName(w); got != "trex - nvim" {
		t.Fatalf("got %q", got)
	}
	a.blocks["b"].cwd = home
	if got := a.windowName(w); got != "~ - nvim" {
		t.Fatalf("home: got %q", got)
	}
	a.blocks["b"].cwd = "/srv/a-really-long-project-directory-name"
	if got := a.windowName(w); got != "a-really-long-p… - nvim" {
		t.Fatalf("long: got %q", got)
	}
	w.Label = "editor" // a label someone chose wins
	if got := a.windowName(w); got != "editor" {
		t.Fatalf("label: got %q", got)
	}
}

func TestPalette(t *testing.T) {
	r := &actions.KeymapResult{Bindings: actions.Defaults(),
		Actions: []actions.ServerAction{{Name: "com.example.clear", Kind: "lua", Title: "Clear Screen"}}}
	p := &palette{items: paletteItems(actions.NewKeymap(r))}
	var split, clear *palItem
	for i := range p.items {
		switch p.items[i].name {
		case "pane.split":
			split = &p.items[i]
		case "com.example.clear":
			clear = &p.items[i]
		case "client.palette":
			t.Fatal("the palette lists itself")
		}
	}
	if split == nil || split.key != "^b %" || split.category != "Pane" {
		t.Fatalf("split: %+v", split)
	}
	if clear == nil || clear.category != "Lua" || clear.title != "Clear Screen" {
		t.Fatalf("server action: %+v", clear)
	}
	p.query = []rune("clrscr")
	p.filter()
	if len(p.rows) == 0 || p.rows[0].it != clear {
		t.Fatalf("clrscr: %+v", p.rows)
	}
	// The command name finds an action too.
	p.query = []rune("split-window")
	p.filter()
	if len(p.rows) == 0 || p.rows[0].it != split {
		t.Fatalf("split-window: %+v", p.rows)
	}
}

func TestNewShellCwd(t *testing.T) {
	a := &App{hostID: "h1", blocks: map[string]*blockInfo{"b": {cwd: "/srv/proj"}}}
	a.view = &rexapi.View{ActiveWindowID: "w", Windows: []rexapi.Window{{WindowID: "w", FocusedBlockID: "b",
		Layers: []rexapi.Layer{{Blocks: []rexapi.Block{{BlockID: "b", HostID: "h1"}}}}}}}
	if got := a.newShellCwd(""); got != "/srv/proj" {
		t.Fatalf("default: got %q", got)
	}
	if got := a.newShellCwd("pane"); got != "/srv/proj" {
		t.Fatalf("pane: got %q", got)
	}
	if got := a.newShellCwd("home"); got != "" {
		t.Fatalf("home: got %q", got)
	}
	a.view.Windows[0].Layers[0].Blocks[0].HostID = "h2"
	if got := a.newShellCwd("pane"); got != "" {
		t.Fatalf("other host: got %q", got)
	}
	a.view.Windows[0].Layers[0].Blocks[0].HostID = "h1"
	a.blocks["b"].cwd = ""
	if got := a.newShellCwd("pane"); got != "" {
		t.Fatalf("unknown cwd: got %q", got)
	}
}

func TestShellLayoutAt(t *testing.T) {
	block := rexapi.ShellLayoutAt("/srv/proj")["block"].(map[string]any)
	if block["options"].(map[string]any)["cwd"] != "/srv/proj" {
		t.Fatalf("got %v", block)
	}
	if _, ok := rexapi.ShellLayoutAt("")["block"].(map[string]any)["options"]; ok {
		t.Fatal("empty cwd sent options")
	}
}
