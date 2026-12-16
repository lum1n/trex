package ui

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"trex/internal/actions"
	"trex/internal/rexapi"
)

func TestChosenRecord(t *testing.T) {
	raw := json.RawMessage(`{"records":[
		{"owner":{"pid":2,"name":"sh"},"program":"sh","reported_at":"2026-12-16T00:00:00Z","command":["sh","x.sh"]},
		{"owner":{"pid":1,"name":"claude"},"program":"claude","cwd":"/src","reported_at":"2026-12-16T00:00:00Z","chosen":true,"trusted":true,"command":["claude","--resume","abc"]}]}`)
	rec := chosenRecord(raw)
	if rec == nil || rec.Program != "claude" || !rec.Trusted || rec.Cwd != "/src" || len(rec.Command) != 3 {
		t.Fatalf("chosen: %+v", rec)
	}
	if rec := chosenRecord(json.RawMessage(`{"records":[]}`)); rec != nil {
		t.Fatalf("no records: %+v", rec)
	}
}

func TestRespawnOptions(t *testing.T) {
	rec := &resumeRecord{Command: []string{"claude", "--resume", "abc"}, Cwd: "/src"}
	for _, c := range []struct {
		name string
		rec  *resumeRecord
		cwd  string
		want map[string]any
	}{
		{"shell in pane dir", nil, "/home/u/p", map[string]any{"cwd": "/home/u/p"}},
		{"shell, dir unknown", nil, "", map[string]any{}},
		{"record's dir wins", rec, "/home/u/p", map[string]any{"command": rec.Command, "cwd": "/src"}},
		{"record without dir", &resumeRecord{Command: []string{"codex"}}, "/p", map[string]any{"command": []string{"codex"}, "cwd": "/p"}},
	} {
		if got := respawnOptions(c.rec, c.cwd); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestExitHint(t *testing.T) {
	if got := exitHint(3); got != "exited 3 · r rerun · x close" {
		t.Fatalf("got %q", got)
	}
}

func TestRespawnAction(t *testing.T) {
	a := actions.Find("pane.respawn")
	if a == nil || a.Command != "respawn-pane" {
		t.Fatalf("pane.respawn: %+v", a)
	}
}

// A repeated r before Rex answers must not split the pane twice, which
// would leave an extra shell beside the respawned one.
func TestReplaceBlockOnce(t *testing.T) {
	a := &App{api: &rexapi.Client{}, calls: make(chan func(), 8), sessionID: "s",
		view: &rexapi.View{ActiveWindowID: "w", Windows: []rexapi.Window{{WindowID: "w", FocusedBlockID: "b",
			Layers: []rexapi.Layer{{Kind: "tiled", Blocks: []rexapi.Block{{BlockID: "b"}}}}}}}}
	a.replaceBlock("b", map[string]any{})
	a.replaceBlock("b", map[string]any{})
	<-a.calls // the first split's answer
	select {
	case <-a.calls:
		t.Fatal("split twice")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestChosenRecordSkipsEmptyAndBad(t *testing.T) {
	// A chosen record without a command can't be rerun; the next is used.
	raw := json.RawMessage(`{"records":[
		{"program":"x","chosen":true,"command":[]},
		{"program":"y","chosen":true,"command":["y"]}]}`)
	if rec := chosenRecord(raw); rec == nil || rec.Program != "y" {
		t.Fatalf("got %+v", rec)
	}
	if rec := chosenRecord(json.RawMessage(`{"records":[{"program":"x","command":["x"]}]}`)); rec != nil {
		t.Fatalf("none chosen: %+v", rec)
	}
	for _, raw := range []string{``, `null`, `not json`} {
		if rec := chosenRecord(json.RawMessage(raw)); rec != nil {
			t.Fatalf("%q: %+v", raw, rec)
		}
	}
}

func TestPaneCwd(t *testing.T) {
	a := &App{hostID: "h1", blocks: map[string]*blockInfo{"b": {cwd: "/srv/proj"}}}
	a.view = &rexapi.View{Windows: []rexapi.Window{
		{WindowID: "w1", Layers: []rexapi.Layer{{Blocks: []rexapi.Block{{BlockID: "a", HostID: "h1"}}}}},
		{WindowID: "w2", Layers: []rexapi.Layer{{Blocks: []rexapi.Block{{BlockID: "b", HostID: "h1"}}}}},
	}}
	// Not only the focused pane: any pane, in any window.
	if got := a.paneCwd("b"); got != "/srv/proj" {
		t.Fatalf("got %q", got)
	}
	if got := a.paneCwd("a"); got != "" {
		t.Fatalf("no info: got %q", got)
	}
	if got := a.paneCwd("gone"); got != "" {
		t.Fatalf("gone: got %q", got)
	}
	a.view.Windows[1].Layers[0].Blocks[0].HostID = "h2"
	if got := a.paneCwd("b"); got != "" {
		t.Fatalf("other host: got %q", got)
	}
	a.view.Windows[1].Layers[0].Blocks[0].HostID = "h1"
	a.hostID = ""
	if got := a.paneCwd("b"); got != "" {
		t.Fatalf("server host unknown: got %q", got)
	}
}
