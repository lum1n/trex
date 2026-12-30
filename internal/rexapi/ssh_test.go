package rexapi

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseSSH(t *testing.T) {
	for in, want := range map[string]SSHTarget{
		"ssh://box":                        {Host: "box"},
		"ssh://vegard@192.168.1.180":       {User: "vegard", Host: "192.168.1.180"},
		"ssh://al@box:2222/run/rex/s.sock": {User: "al", Host: "box", Port: "2222", Socket: "/run/rex/s.sock"},
		"ssh://[2001:db8::1]:22":           {Host: "2001:db8::1", Port: "22"},
	} {
		got, err := ParseServer(in)
		if err != nil || got != (Server{SSH: want}) {
			t.Errorf("ParseServer(%q) = %+v, %v", in, got, err)
		}
		if got.SSH.String() != in {
			t.Errorf("String() = %q, want %q", got.SSH.String(), in)
		}
	}
	for _, bad := range []string{"ssh://", "ssh://a:b@box", "ssh://box?x=1", "ftp://box"} {
		if _, err := ParseServer(bad); err == nil {
			t.Errorf("ParseServer(%q) succeeded", bad)
		}
	}
	if c, err := Candidates("ssh://vegard@192.168.1.180"); err != nil || len(c) != 1 || c[0].SSH.Host != "192.168.1.180" {
		t.Errorf("Candidates = %+v, %v", c, err)
	}
}

// fakeSSH puts an ssh on PATH that runs the remote command here, and a rex
// whose dial-stdio connects to addr with nc.
func fakeSSH(t *testing.T, addr string) string {
	if _, err := exec.LookPath("nc"); err != nil {
		t.Skip("needs nc")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("ssh", `printf '%s\n' "$@" >>`+log+`
for a; do last=$a; done
exec sh -c "$last"
`)
	host, port, _ := strings.Cut(addr, ":")
	write("rex", `[ "$1 $2" = "__internal dial-stdio" ] || { echo "rex: bad args $*" >&2; exit 2; }
exec nc `+host+` `+port+`
`)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return log
}

func TestDialSSH(t *testing.T) {
	s := fakeServer(t)
	defer s.Close()
	log := fakeSSH(t, strings.TrimPrefix(s.URL, "http://"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv, err := ParseServer("ssh://vegard@box:2222")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Dial(ctx, srv, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var fast struct{ V string }
	if err := c.Call(ctx, "fast", nil, &fast); err != nil || fast.V != "fast" {
		t.Fatalf("fast %v %v", fast, err)
	}
	args, _ := os.ReadFile(log)
	for _, want := range []string{"BatchMode=yes", "-p\n2222", "vegard@box"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("ssh args lack %q:\n%s", want, args)
		}
	}
}

func TestDialSSHError(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\necho 'vegard@box: Permission denied (publickey).' >&2\nexit 255\n"), 0o755)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := Dial(ctx, Server{SSH: SSHTarget{Host: "box"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("error %v", err)
	}
}

// What ssh wrote before it exited is still there to read: exiting must not
// close the pipe under the reader.
func TestSSHOutputSurvivesExit(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nprintf hello\necho 'connection reset' >&2\n"), 0o755)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	c, err := SSHTarget{Host: "box"}.dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-c.(*sshConn).done:
	case <-time.After(5 * time.Second):
		t.Fatal("ssh did not exit")
	}
	b := make([]byte, 16)
	if n, err := c.Read(b); err != nil || string(b[:n]) != "hello" {
		t.Fatalf("read %q, %v", b[:n], err)
	}
	if _, err := c.Read(b); err == nil || err.Error() != "connection reset" {
		t.Fatalf("after the output: %v, want ssh's error", err)
	}
}

func TestPrivateDir(t *testing.T) {
	d := filepath.Join(t.TempDir(), "ctl")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if !privateDir(d, os.Getuid()) {
		t.Error("refused a private directory of ours")
	}
	if privateDir(d, os.Getuid()+1) {
		t.Error("accepted another user's directory")
	}
	link := d + "-link"
	if err := os.Symlink(d, link); err != nil {
		t.Fatal(err)
	}
	if privateDir(link, os.Getuid()) {
		t.Error("accepted a symlink")
	}
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if privateDir(d, os.Getuid()) {
		t.Error("accepted a directory others can read")
	}
}
