package rexapi

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCandidates(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"unix:///tmp/rex.sock", []string{"sock:/tmp/rex.sock"}},
		{"/tmp/rex.sock", []string{"sock:/tmp/rex.sock"}},
		{"10.0.0.2:7297", []string{"ws://10.0.0.2:7297", "wss://10.0.0.2:7297"}},
		{"wss://studio.example:443", []string{"wss://studio.example:443"}},
		{"studio.tail1234.ts.net", []string{"wss://studio.tail1234.ts.net", "wss://studio.tail1234.ts.net:7297", "ws://studio.tail1234.ts.net:7297"}},
	} {
		got, err := Candidates(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		var s []string
		for _, g := range got {
			if g.Socket != "" {
				s = append(s, "sock:"+g.Socket)
			} else {
				s = append(s, g.BaseURL)
			}
		}
		if strings.Join(s, " ") != strings.Join(c.want, " ") {
			t.Errorf("Candidates(%q) = %v, want %v", c.in, s, c.want)
		}
	}
	if _, err := Candidates("not a host!"); err == nil {
		t.Error("accepted a bad address")
	}
}

func TestDialEndpointsSkipsMissingSockets(t *testing.T) {
	_, _, err := DialEndpoints(context.Background(), []string{"unix:///nonexistent/rex.sock"}, nil)
	if err == nil || !strings.Contains(err.Error(), "no such socket") {
		t.Fatalf("err = %v", err)
	}
}

func TestShortErr(t *testing.T) {
	in := "connect to rex server: failed to WebSocket dial: failed to send handshake request: Get \"http://10.0.0.2:1/api/control\": dial tcp 10.0.0.2:1: connect: connection refused"
	if got := shortErr(errorString(in)); got != "connect: connection refused" {
		t.Fatalf("got %q", got)
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }

func TestFindHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("REX_HOME", "")
	if h := FindHome(); h.Endpoint != "" {
		t.Fatalf("no file: %+v", h)
	}
	os.MkdirAll(filepath.Join(dir, "rex"), 0o700)
	os.WriteFile(filepath.Join(dir, "rex", "home.json"), []byte(`{"version":1,"endpoint":"studio.ts.net","host_id":"abc","label":"studio"}`), 0o600)
	if h := FindHome(); h.Endpoint != "studio.ts.net" || h.HostID != "abc" || h.Label != "studio" {
		t.Fatalf("file: %+v", h)
	}
	t.Setenv("REX_HOME", "10.0.0.9:7297")
	if h := FindHome(); h.Endpoint != "10.0.0.9:7297" {
		t.Fatalf("env: %+v", h)
	}
}

func TestFindHost(t *testing.T) {
	hs := []Host{{Label: "Studio"}, {Label: "attic"}}
	if h, ok := FindHost(hs, "studio"); !ok || h.Label != "Studio" {
		t.Fatalf("got %+v %v", h, ok)
	}
	if _, ok := FindHost(hs, "nope"); ok {
		t.Fatal("found nope")
	}
}
