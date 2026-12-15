package rexdata

import (
	"bytes"
	"testing"
)

func run(t *testing.T, nonce uint64, chunks [][]byte) (string, []Message) {
	t.Helper()
	var out bytes.Buffer
	var msgs []Message
	s := NewSplitter(nonce, func(b []byte) { out.Write(b) }, func(m Message) { msgs = append(msgs, m) })
	for _, c := range chunks {
		s.Write(c)
	}
	return out.String(), msgs
}

func TestSplitterWhole(t *testing.T) {
	in := "hello\x1b_rex1;42;{\"type\":\"resize\",\"cols\":80,\"rows\":24}\x1b\\world\x1b[1m"
	out, msgs := run(t, 42, [][]byte{[]byte(in)})
	if out != "hello"+"world\x1b[1m" {
		t.Fatalf("output %q", out)
	}
	if len(msgs) != 1 || msgs[0].Type != "resize" || msgs[0].Cols != 80 || msgs[0].Rows != 24 {
		t.Fatalf("msgs %+v", msgs)
	}
}

func TestSplitterEveryCut(t *testing.T) {
	in := []byte("ab\x1b_rex1;42;{\"type\":\"child_exited\",\"exit_code\":3}\x1b\\cd\x1b_rex1;42;{\"type\":\"theme\"}\x1b\\e")
	for cut := 0; cut <= len(in); cut++ {
		for cut2 := cut; cut2 <= len(in); cut2++ {
			out, msgs := run(t, 42, [][]byte{in[:cut], in[cut:cut2], in[cut2:]})
			if out != "abcde" {
				t.Fatalf("cut %d/%d: output %q", cut, cut2, out)
			}
			if len(msgs) != 2 || msgs[0].Type != "child_exited" || *msgs[0].ExitCode != 3 || msgs[1].Type != "theme" {
				t.Fatalf("cut %d/%d: msgs %+v", cut, cut2, msgs)
			}
		}
	}
}

func TestSplitterWrongNonce(t *testing.T) {
	in := "x\x1b_rex1;7;{\"type\":\"resize\"}\x1b\\y"
	out, msgs := run(t, 42, [][]byte{[]byte(in)})
	if out != in || len(msgs) != 0 {
		t.Fatalf("output %q msgs %v", out, msgs)
	}
	// A prefix of our nonce that diverges later.
	in2 := "\x1b_rex1;421;{}\x1b\\"
	out, msgs = run(t, 42, [][]byte{[]byte(in2[:8]), []byte(in2[8:])})
	if out != in2 || len(msgs) != 0 {
		t.Fatalf("output %q msgs %v", out, msgs)
	}
}

func TestSplitterTrailingEsc(t *testing.T) {
	out, _ := run(t, 42, [][]byte{[]byte("a\x1b"), []byte("[2Jb")})
	if out != "a\x1b[2Jb" {
		t.Fatalf("output %q", out)
	}
}
