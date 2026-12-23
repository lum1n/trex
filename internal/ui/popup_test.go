package ui

import (
	"testing"

	"trex/internal/rexapi"
)

func popupView(active, focused, state string, label string) *rexapi.View {
	tiled := rexapi.Layer{LayerID: "layer:t1", Kind: "tiled", Blocks: []rexapi.Block{{BlockID: "block:a"}}}
	float := rexapi.Layer{LayerID: "layer:f", Kind: "floating", State: state, Blocks: []rexapi.Block{{BlockID: "block:p", Label: label}}}
	return &rexapi.View{
		ActiveWindowID: active,
		Windows: []rexapi.Window{
			{WindowID: "window:1", FocusedBlockID: focused, Layers: []rexapi.Layer{tiled, float}},
			{WindowID: "window:2", FocusedBlockID: "block:b", Layers: []rexapi.Layer{{LayerID: "layer:t2", Kind: "tiled", Blocks: []rexapi.Block{{BlockID: "block:b"}}}}},
		},
	}
}

func TestPopupStep(t *testing.T) {
	for _, c := range []struct {
		name  string
		v     *rexapi.View
		known string
		want  popupOp
	}{
		{"none yet", popupView("window:1", "block:a", "", "logs"), "", popupCreate},
		{"focused hides", popupView("window:1", "block:p", "", popupLabel), "", popupHide},
		{"minimized shows", popupView("window:1", "block:a", "minimized", popupLabel), "", popupShow},
		{"behind shows", popupView("window:1", "block:a", "", popupLabel), "", popupShow},
		{"other window moves", popupView("window:2", "block:b", "minimized", popupLabel), "", popupMove},
		{"known by id after rename", popupView("window:1", "block:p", "", "renamed"), "block:p", popupHide},
		{"gone id falls back to label", popupView("window:1", "block:a", "minimized", popupLabel), "block:gone", popupShow},
	} {
		op, block, layer := popupStep(c.v, c.known)
		if op != c.want {
			t.Errorf("%s: op %v, want %v", c.name, op, c.want)
		}
		if op != popupCreate && (block != "block:p" || layer != "layer:f") {
			t.Errorf("%s: block %q layer %q", c.name, block, layer)
		}
	}
	// A tiled block with the label isn't the popup.
	v := popupView("window:1", "block:a", "", "logs")
	v.Windows[0].Layers[0].Blocks[0].Label = popupLabel
	if op, _, _ := popupStep(v, ""); op != popupCreate {
		t.Errorf("tiled block taken for the popup: %v", op)
	}
}

// With no tiled pane to float it from, toggling must not make a shell it
// can't place: Rex would keep it outside any window.
func TestPopupAnchor(t *testing.T) {
	v := popupView("window:1", "block:a", "", "logs")
	v.Windows[0].Layers[0].Layout = &rexapi.Node{BlockID: "block:a"}
	if got := popupAnchor(&v.Windows[0], ""); got != "block:a" {
		t.Fatalf("tiled pane: got %q", got)
	}
	if got := popupAnchor(&v.Windows[0], "block:a"); got != "" {
		t.Fatalf("only the popup itself: got %q", got)
	}
	v.Windows[0].Layers = v.Windows[0].Layers[1:]
	if got := popupAnchor(&v.Windows[0], ""); got != "" {
		t.Fatalf("floating only: got %q", got)
	}
	if got := popupAnchor(nil, ""); got != "" {
		t.Fatalf("no window: got %q", got)
	}
}

func TestPopupStepNoView(t *testing.T) {
	if op, block, layer := popupStep(nil, "block:p"); op != popupCreate || block != "" || layer != "" {
		t.Fatalf("nil view: %v %q %q", op, block, layer)
	}
}

func TestPopupCwd(t *testing.T) {
	a := &App{hostID: "h1", blocks: map[string]*blockInfo{"block:a": {cwd: "/srv/proj"}}}
	a.view = popupView("window:1", "block:a", "", "logs")
	a.view.Windows[0].Layers[0].Blocks[0].HostID = "h1"
	if got := a.popupCwd(); got != "/srv/proj" {
		t.Fatalf("got %q", got)
	}
	a.view.Windows[0].Layers[0].Blocks[0].HostID = "h2"
	if got := a.popupCwd(); got != "" {
		t.Fatalf("other host: got %q", got)
	}
	a.blocks["block:a"].cwd = ""
	a.view.Windows[0].Layers[0].Blocks[0].HostID = "h1"
	if got := a.popupCwd(); got != "" {
		t.Fatalf("unknown cwd: got %q", got)
	}
	a.view = popupView("window:2", "block:b", "", "logs")
	if got := a.popupCwd(); got != "" {
		t.Fatalf("pane without info: got %q", got)
	}
}

// The editor pane needs a tiled pane to float from too: without one, no
// editor may start, or it would run on outside any window.
func TestEditScrollbackNeedsAnchor(t *testing.T) {
	a := New(&rexapi.Client{Server: rexapi.Server{Socket: "/tmp/rex.sock"}}, Options{})
	a.view = popupView("window:1", "block:p", "", "shell")
	a.view.Windows[0].Layers = a.view.Windows[0].Layers[1:]
	a.editScrollback()
	if want := "edit-scrollback" + noAnchor; a.message != want || !a.msgErr {
		t.Fatalf("message %q, want %q", a.message, want)
	}
}
