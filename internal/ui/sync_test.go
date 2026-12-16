package ui

import (
	"reflect"
	"testing"

	"trex/internal/rexapi"
)

func syncWindow(focused string) *rexapi.Window {
	return &rexapi.Window{WindowID: "window:1", FocusedBlockID: focused, Layers: []rexapi.Layer{
		{Kind: "tiled", Blocks: []rexapi.Block{{BlockID: "a"}, {BlockID: "b"}, {BlockID: "c"}}},
		{Kind: "floating", Blocks: []rexapi.Block{{BlockID: "popup"}}},
	}}
}

func TestSyncTargets(t *testing.T) {
	if got := syncTargets(syncWindow("b")); !reflect.DeepEqual(got, []string{"a", "c"}) {
		t.Errorf("tiled focus: %v", got)
	}
	if got := syncTargets(syncWindow("popup")); got != nil {
		t.Errorf("floating focus should stay local: %v", got)
	}
}

func TestSetSync(t *testing.T) {
	a := &App{view: &rexapi.View{ActiveWindowID: "window:1", Windows: []rexapi.Window{*syncWindow("a")}}}
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{"sync", true},
		{"sync", false},
		{"setw synchronize-panes on", true},
		{"setw -g synchronize-panes on", true},
		{"set-window-option synchronize-panes off", false},
		{"synchronize-panes", true},
	} {
		a.runOne(c.cmd)
		if a.syncOn() != c.want {
			t.Errorf("%s: sync %v, want %v", c.cmd, a.syncOn(), c.want)
		}
	}
	a.runOne("sync bogus")
	if !a.syncOn() || !a.msgErr {
		t.Errorf("bad value should leave sync on and show an error")
	}
}
