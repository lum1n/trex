package ui

import (
	"testing"

	"trex/internal/screen"
)

func TestHexColor(t *testing.T) {
	if c, ok := hexColor("#1e2030"); !ok || c != screen.RGB(0x1e, 0x20, 0x30) {
		t.Fatalf("#1e2030: %v %v", c, ok)
	}
	for _, s := range []string{"", "1e2030", "#1e203", "#1e20300", "#gggggg", "##12345", "#+12345"} {
		if c, ok := hexColor(s); ok {
			t.Errorf("hexColor(%q) = %v, want not ok", s, c)
		}
	}
}

func TestPillStyles(t *testing.T) {
	edge, body := pillStyles(pillRed)
	if edge != (screen.Style{FG: pillRed}) || body != (screen.Style{FG: pillRed, Attrs: screen.Inverse | screen.Bold}) {
		t.Fatalf("red: %+v %+v", edge, body)
	}
	// The muted pill fills behind normal text instead of reverse grey.
	edge, body = pillStyles(pillMuted)
	if edge != (screen.Style{FG: muted}) || body != (screen.Style{BG: muted, Attrs: screen.Bold}) {
		t.Fatalf("muted: %+v %+v", edge, body)
	}
}

func TestSetAccent(t *testing.T) {
	old := accent
	defer setAccent(old)
	c := screen.RGB(0x12, 0x34, 0x56)
	setAccent(c)
	if styleBorderActive.FG != c || stAccent != (screen.Style{FG: c, Attrs: screen.Bold}) ||
		styleTabActive != (screen.Style{FG: c, Attrs: screen.Inverse | screen.Bold}) ||
		pillAccent != c || pillBlue != c || pillCyan != c {
		t.Fatalf("accent not applied: border %v accent %v tab %v", styleBorderActive, stAccent, styleTabActive)
	}
	if pillGrey != pillMuted || styleFrame.FG != muted {
		t.Fatalf("accent leaked into muted styles: %v %v", pillGrey, styleFrame)
	}
	// The default accent is the theme's foreground.
	setAccent(screen.Color{})
	if !styleBorderActive.FG.IsDefault() {
		t.Fatalf("default accent: %v", styleBorderActive)
	}
}
