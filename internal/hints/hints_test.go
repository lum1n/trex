package hints

import (
	"strings"
	"testing"
)

type want struct {
	kind Kind
	text string
}

func check(t *testing.T, line string, ws ...want) []Match {
	t.Helper()
	got := Find(line)
	if len(got) != len(ws) {
		t.Fatalf("%q: got %v, want %v", line, got, ws)
	}
	for i, w := range ws {
		if got[i].Kind != w.kind || got[i].Text != w.text {
			t.Errorf("%q #%d: got %s %q, want %s %q", line, i, got[i].Kind, got[i].Text, w.kind, w.text)
		}
		if r := []rune(line); string(r[got[i].Start:got[i].End]) != got[i].Text {
			t.Errorf("%q #%d: offsets %d..%d don't cover %q", line, i, got[i].Start, got[i].End, got[i].Text)
		}
	}
	return got
}

func TestURLs(t *testing.T) {
	check(t, "see https://example.com/a?b=c#d for more", want{URL, "https://example.com/a?b=c#d"})
	check(t, "(https://en.wikipedia.org/wiki/Foo_(bar)).", want{URL, "https://en.wikipedia.org/wiki/Foo_(bar)"})
	check(t, "go to http://x.io/path.", want{URL, "http://x.io/path"})
	check(t, `href="https://a.b/c"`, want{URL, "https://a.b/c"})
	check(t, "[docs](https://a.b/c)", want{URL, "https://a.b/c"})
	check(t, "nothing://", nil...)
	ms := check(t, "→ https://ünï.example/ü ok", want{URL, "https://ünï.example/ü"})
	if ms[0].Start != 2 {
		t.Errorf("rune offset: got %d", ms[0].Start)
	}
}

func TestPorts(t *testing.T) {
	ms := check(t, "Listening on localhost:3000, and 127.0.0.1:8080 and [::1]:9000",
		want{Port, "localhost:3000"}, want{Port, "127.0.0.1:8080"}, want{Port, "[::1]:9000"})
	if ms[0].Port != 3000 || ms[0].OpenURL() != "http://localhost:3000" {
		t.Errorf("got %+v %q", ms[0], ms[0].OpenURL())
	}
	if ms[1].OpenURL() != "http://localhost:8080" {
		t.Errorf("got %q", ms[1].OpenURL())
	}
	check(t, "localhost:99999", nil...)
	// Inside a URL the URL wins.
	check(t, "http://localhost:5173/", want{URL, "http://localhost:5173/"})
}

func TestIPs(t *testing.T) {
	ms := check(t, "ping 192.168.1.20 and 10.0.0.1:22", want{IP, "192.168.1.20"}, want{IP, "10.0.0.1:22"})
	if ms[1].OpenURL() != "http://10.0.0.1:22" {
		t.Errorf("got %q", ms[1].OpenURL())
	}
	check(t, "999.1.1.1", nil...)
	check(t, "version 1.2.3.4.5", nil...)
}

func TestPaths(t *testing.T) {
	ms := check(t, "internal/ui/app.go:42:7: undefined: foo",
		want{Path, "internal/ui/app.go:42:7"})
	if ms[0].Path != "internal/ui/app.go" || ms[0].Line != 42 {
		t.Errorf("got %+v", ms[0])
	}
	check(t, "edit ~/.config/rex/init.lua now", want{Path, "~/.config/rex/init.lua"})
	check(t, "cd /usr/local/bin.", want{Path, "/usr/local/bin"})
	check(t, "./build.sh and ../x/y", want{Path, "./build.sh"}, want{Path, "../x/y"})
	ms = check(t, "main.go:12 failed", want{Path, "main.go:12"})
	if ms[0].Path != "main.go" || ms[0].Line != 12 {
		t.Errorf("got %+v", ms[0])
	}
	check(t, "M  README.md", want{Path, "README.md"})
	check(t, "--prefix=/opt/x", want{Path, "/opt/x"})
	// Not paths.
	check(t, "a word, 1/2 and 2024/01/02, v1.2.3, 3.14", nil...)
}

func TestSHAs(t *testing.T) {
	check(t, "4c148a3 init", want{SHA, "4c148a3"})
	check(t, "commit 4c148a3fc78216d0f0e422ab98b59cc865d4bdb3", want{SHA, "4c148a3fc78216d0f0e422ab98b59cc865d4bdb3"})
	// Numbers, hex words and short hex aren't hashes.
	check(t, "1234567 deadbeef abc123", nil...)
	// Part of a path, the path wins.
	check(t, "objects/4c/148a3fc7.pack", want{Path, "objects/4c/148a3fc7.pack"})
}

func TestMixed(t *testing.T) {
	check(t, "4c148a3 fix https://github.com/x/y/pull/1 in src/a.go:3 (localhost:8080)",
		want{SHA, "4c148a3"}, want{URL, "https://github.com/x/y/pull/1"},
		want{Path, "src/a.go:3"}, want{Port, "localhost:8080"})
}

func TestLabels(t *testing.T) {
	for _, n := range []int{0, 1, 5, 26, 27, 100, 500, Max, Max + 10} {
		ls := Labels(n)
		if len(ls) != min(n, Max) {
			t.Fatalf("Labels(%d): %d labels", n, len(ls))
		}
		seen := map[string]bool{}
		for i, l := range ls {
			if len(l) < 1 || len(l) > 2 || seen[l] {
				t.Fatalf("Labels(%d): bad or repeated label %q", n, l)
			}
			seen[l] = true
			if i > 0 && len(l) < len(ls[i-1]) {
				t.Fatalf("Labels(%d): %q after %q", n, l, ls[i-1])
			}
			for _, o := range ls {
				if o != l && strings.HasPrefix(o, l) {
					t.Fatalf("Labels(%d): %q is the start of %q", n, l, o)
				}
			}
		}
	}
	if ls := Labels(3); strings.Join(ls, "") != "asd" {
		t.Fatalf("got %v", ls)
	}
	// Just over one letter each: as many single letters as possible.
	ls := Labels(27)
	singles := 0
	for _, l := range ls {
		if len(l) == 1 {
			singles++
		}
	}
	if singles != 25 {
		t.Fatalf("Labels(27): %d single letters", singles)
	}
}
