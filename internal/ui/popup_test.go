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
