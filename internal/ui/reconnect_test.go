package ui

import (
	"strings"
	"testing"

	"trex/internal/rexapi"
	"trex/internal/screen"
)

func gridRow(g *screen.Grid, y int) string {
	var b strings.Builder
	for x := 0; x < g.W; x++ {
		if c := g.At(x, y); c != nil {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

func TestReconnectingPillInEveryLayout(t *testing.T) {
	for _, lay := range layoutNames {
		a := New(&rexapi.Client{Server: rexapi.Server{Socket: "/tmp/rex.sock"}}, Options{Layout: lay})
		a.W, a.H = 100, 30
		a.view = popupView("window:1", "block:a", "", "logs")
		a.view.Label = "demo"
		a.reconnecting = 3
		g, _ := a.frame()
		if row := gridRow(g, 0); !strings.Contains(row, "reconnecting… (attempt 3)") {
			t.Errorf("%s: no pill on the top row: %q", lay, row)
		}
		a.reconnecting = 0
		g, _ = a.frame()
		if row := gridRow(g, 0); strings.Contains(row, "reconnecting") {
			t.Errorf("%s: pill after reconnecting: %q", lay, row)
		}
	}
}

func TestReconnectGivesUpAfterAboutNinetySeconds(t *testing.T) {
	var total int64
	for i := range reconnectAttempts {
		total += int64(reconnectDelay(i))
	}
	if s := total / 1e9; s < 80 || s > 100 {
		t.Fatalf("retries span %d s", s)
	}
}
