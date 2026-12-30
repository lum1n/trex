package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"trex/internal/rexapi"
	"trex/internal/screen"
)

func TestMatchLine(t *testing.T) {
	for _, c := range []struct {
		line, q string
		want    []searchMatch
	}{
		{"Error: error again", "error", []searchMatch{{0, 5}, {7, 5}}},
		{"Error: error again", "Error", []searchMatch{{0, 5}}},
		{"aaaa", "aa", []searchMatch{{0, 2}, {2, 2}}},
		{"€ cost: 5€", "5€", []searchMatch{{8, 2}}},
		{"nothing", "x", nil},
		{"x", "", nil},
	} {
		got := matchLine(c.line, c.q)
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("matchLine(%q, %q) = %v, want %v", c.line, c.q, got, c.want)
		}
	}
}

func TestFindHits(t *testing.T) {
	text := "make\nFAIL one\nok\nfail two fail three\n"
	hits, total := findHits(text, "fail", 0)
	if total != 3 || len(hits) != 3 {
		t.Fatalf("total %d hits %d", total, len(hits))
	}
	if h := hits[0]; h.line != 1 || h.col != 0 || h.fromEnd != 2 || h.text != "FAIL one" {
		t.Errorf("first hit %+v", h)
	}
	if h := hits[2]; h.line != 3 || h.col != 9 || h.fromEnd != 0 {
		t.Errorf("last hit %+v", h)
	}
	// Keeping fewer keeps the newest, with their counts from the end.
	hits, total = findHits(text, "fail", 2)
	if total != 3 || len(hits) != 2 || hits[0].fromEnd != 1 || hits[1].fromEnd != 0 {
		t.Errorf("kept %+v total %d", hits, total)
	}
}

func TestLocateMatch(t *testing.T) {
	// The mirror has less history than the server, so hits are counted
	// from the bottom.
	rows := []string{"fail b", "", "x fail c", "fail d   "}
	cases := []struct {
		fromEnd  int
		row, col int
	}{
		{0, 3, 0}, {1, 2, 2}, {2, 0, 0}, {5, 0, 0},
	}
	for _, c := range cases {
		row, col, n, ok := locateMatch(rows, "fail", c.fromEnd)
		if !ok || row != c.row || col != c.col || n != 4 {
			t.Errorf("fromEnd %d: row %d col %d n %d ok %v", c.fromEnd, row, col, n, ok)
		}
	}
	if _, _, _, ok := locateMatch(rows, "nope", 0); ok {
		t.Error("found a match that isn't there")
	}
}

func TestPaneOrder(t *testing.T) {
	w := rexapi.Window{
		WindowID: "window:1",
		Layers: []rexapi.Layer{
			{Kind: "tiled", Blocks: []rexapi.Block{{BlockID: "block:b"}, {BlockID: "block:a"}},
				Layout: &rexapi.Node{Rect: [4]float64{0, 0, 1, 1}, Split: &rexapi.Split{Direction: "horizontal", Ratio: 0.5,
					Before: &rexapi.Node{Rect: [4]float64{0, 0, 0.5, 1}, BlockID: "block:a"},
					After:  &rexapi.Node{Rect: [4]float64{0.5, 0, 0.5, 1}, BlockID: "block:b"}}}},
			{Kind: "floating", State: "minimized", Bounds: [4]float64{0.1, 0.1, 0.8, 0.8}, Blocks: []rexapi.Block{{BlockID: "block:p"}}},
		},
	}
	var got []string
	for _, b := range paneOrder(w) {
		got = append(got, b.BlockID)
	}
	if strings.Join(got[:2], " ") != "block:a block:b" || len(got) != 3 || got[2] != "block:p" {
		t.Errorf("order %v", got)
	}
}

// TestFetchScrollback reads a pane's text in parts: format's first part,
// then blob_read from the byte offset of what has arrived.
func TestFetchScrollback(t *testing.T) {
	full := strings.Repeat("ünïcode line\n", 50)
	part := 100
	var offsets []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"rex.control.v1"}})
		if err != nil {
			return
		}
		ctx := context.Background()
		c.Read(ctx)
		c.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":"rex.control.v1","limits":{"max_message_bytes":65536},"client":{"id":"client:1"},"api_revision":25}`))
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID      string `json:"id"`
				Method  string `json:"method"`
				Payload struct {
					Args map[string]any `json:"args"`
				} `json:"payload"`
			}
			json.Unmarshal(data, &req)
			var res any
			switch req.Method {
			case "com.superlogical.terminal.format":
				a := req.Payload.Args
				if a["trim"] != true || a["unwrap"] != true || a["format"] != "text" || a["max_bytes"] == nil {
					t.Errorf("format args %v", a)
				}
				res = map[string]any{"content": full[:part], "id": 7, "total": len(full), "eof": false}
			case "com.superlogical.terminal.blob_read":
				off := int(req.Payload.Args["offset"].(float64))
				offsets = append(offsets, off)
				end := min(len(full), off+part)
				res = map[string]any{"id": 7, "data": full[off:end], "total": len(full), "eof": end == len(full)}
			}
			b, _ := json.Marshal(map[string]any{"type": "response", "id": req.ID, "seq": 1, "payload": res})
			c.Write(ctx, websocket.MessageText, b)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	api, err := rexapi.Dial(ctx, rexapi.Server{BaseURL: "ws://" + strings.TrimPrefix(srv.URL, "http://")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	got, err := fetchScrollback(ctx, api, "session:1", "block:1")
	if err != nil {
		t.Fatal(err)
	}
	if got != full {
		t.Fatalf("got %d bytes, want %d", len(got), len(full))
	}
	if len(offsets) == 0 || offsets[0] != part {
		t.Errorf("offsets %v", offsets)
	}
}

func TestSearchAllOrder(t *testing.T) {
	sa := &searchAll{}
	late := searchTarget{block: "block:b", order: [3]int{1, 0, 0}}
	early := searchTarget{block: "block:a", order: [3]int{0, 2, 1}}
	sa.add(late, []textHit{{line: 4}, {line: 1}})
	sa.add(early, []textHit{{line: 9}})
	if sa.sel != 0 || sa.hits[0].block != "block:a" || sa.hits[1].line != 1 || sa.hits[2].line != 4 {
		t.Fatalf("sel %d order %+v %+v %+v", sa.sel, *sa.hits[0], *sa.hits[1], *sa.hits[2])
	}
	// Once moved, the selection stays on its hit.
	sa.sel, sa.moved = 2, true
	sa.add(searchTarget{block: "block:0", order: [3]int{0, 0, 0}}, []textHit{{line: 0}})
	if h := sa.hits[sa.sel]; h.block != "block:b" || h.line != 4 {
		t.Fatalf("selection moved to %+v", *h)
	}
}

// Wide characters before a match take more columns than runes, so the text
// shown before it can reach back past the start of the line.
func TestDrawHitAfterWideCharacters(t *testing.T) {
	line := strings.Repeat("日", 12) + "error"
	hits, _ := findHits(line, "error", 0)
	for w := 10; w <= 120; w++ {
		g := screen.NewGrid(w, 1)
		(&searchAll{}).drawHit(g, &searchHit{textHit: hits[0]}, 0, 0, w, false)
		if row := gridRow(g, 0); w >= 60 && !strings.Contains(row, "error") {
			t.Errorf("width %d: no match in %q", w, row)
		}
	}
}
