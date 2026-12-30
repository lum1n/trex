package rexapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SSHTarget is a Rex server reached through ssh, as an ssh://[USER@]HOST[:PORT][/SOCKET]
// endpoint names it. TRex runs rex's dial-stdio on the host and speaks to
// the server over ssh's standard input and output.
type SSHTarget struct {
	User   string
	Host   string
	Port   string
	Socket string // the server's socket on the host; empty for its default
}

func parseSSH(s string) (SSHTarget, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return SSHTarget{}, fmt.Errorf("ssh endpoint %q must be written as ssh://[user@]host[:port][/socket]", s)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return SSHTarget{}, fmt.Errorf("ssh endpoint %q must not include a query or fragment", s)
	}
	t := SSHTarget{Host: u.Hostname(), Port: u.Port()}
	if u.User != nil {
		if _, ok := u.User.Password(); ok {
			return SSHTarget{}, fmt.Errorf("ssh endpoint %q must not include a password", s)
		}
		t.User = u.User.Username()
		if t.User == "" {
			return SSHTarget{}, fmt.Errorf("ssh endpoint %q has an empty user before @", s)
		}
	}
	if p := u.Path; p != "" && p != "/" {
		t.Socket = p
	}
	return t, nil
}

// String gives the target back as an ssh:// endpoint.
func (t SSHTarget) String() string {
	u := url.URL{Scheme: "ssh", Host: t.Host, Path: t.Socket}
	if t.Port != "" {
		u.Host = net.JoinHostPort(t.Host, t.Port)
	}
	if t.User != "" {
		u.User = url.User(t.User)
	}
	return u.String()
}

// remoteCommand runs rex's dial-stdio on the host. A non-interactive ssh
// shell often lacks the directories rex installs to, so they are added.
func (t SSHTarget) remoteCommand() string {
	rex := "rex"
	if t.Socket != "" {
		rex += " -S " + shellQuote(t.Socket)
	}
	return `sh -c 'PATH="$PATH:$HOME/.local/bin:/usr/local/bin:/opt/homebrew/bin"; exec ` +
		strings.ReplaceAll(rex, `'`, `'\''`) + ` __internal dial-stdio'`
}

func shellQuote(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `'\''`) + `'`
}

func (t SSHTarget) args() []string {
	args := []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"}
	if dir := sshControlDir(); dir != "" {
		// Share one ssh connection between the control and data streams.
		args = append(args, "-o", "ControlMaster=auto",
			"-o", "ControlPath="+filepath.Join(dir, "%C"), "-o", "ControlPersist=60")
	}
	if t.Port != "" {
		args = append(args, "-p", t.Port)
	}
	host := t.Host
	if t.User != "" {
		host = t.User + "@" + host
	}
	return append(args, "--", host, t.remoteCommand())
}

var (
	controlDirOnce sync.Once
	controlDir     string
)

// sshControlDir is a private directory for ssh's shared-connection sockets.
// It sits in /tmp, not $TMPDIR, because a socket path must be short and
// macOS's $TMPDIR is long.
func sshControlDir() string {
	controlDirOnce.Do(func() {
		d := filepath.Join("/tmp", "trex-ssh-"+strconv.Itoa(os.Getuid()))
		if err := os.MkdirAll(d, 0o700); err != nil {
			return
		}
		if privateDir(d, os.Getuid()) {
			controlDir = d
		}
	})
	return controlDir
}

// privateDir reports whether d is a directory that uid owns and only uid can
// use. Anyone can make a directory in /tmp first; its owner could open it up
// later and put a socket of their own where ssh looks for its master.
func privateDir(d string, uid int) bool {
	fi, err := os.Lstat(d)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == uid
}

// dialSSH starts ssh and returns its standard input and output as a connection.
func (t SSHTarget) dial(ctx context.Context) (net.Conn, error) {
	cmd := exec.Command("ssh", t.args()...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Not StdoutPipe: Wait closes that as soon as ssh exits, dropping
	// output that hasn't been read yet and the EOF that Read looks for.
	stdout, w, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	cmd.Stdout = w
	c := &sshConn{target: t, cmd: cmd, stdin: stdin, stdout: stdout, done: make(chan struct{})}
	cmd.Stderr = &c.stderr
	err = cmd.Start()
	w.Close()
	if err != nil {
		stdout.Close()
		return nil, fmt.Errorf("ssh %s: %w", t.Host, err)
	}
	go func() {
		c.waitErr = cmd.Wait()
		close(c.done)
	}()
	// A context that ends before the connection is set up stops ssh.
	stop := context.AfterFunc(ctx, func() { c.Close() })
	c.stopCtx = stop
	return c, nil
}

type sshConn struct {
	target  SSHTarget
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  lockedBuffer
	done    chan struct{}
	waitErr error
	stopCtx func() bool
	once    sync.Once
}

func (c *sshConn) Read(p []byte) (int, error) {
	n, err := c.stdout.Read(p)
	if n > 0 && c.stopCtx != nil {
		// Set up: the dial context no longer governs the connection.
		c.stopCtx()
	}
	if err == io.EOF {
		select {
		case <-c.done:
		case <-time.After(time.Second):
		}
		if msg := strings.TrimSpace(c.stderr.String()); msg != "" {
			return n, errors.New(lastLine(msg))
		}
	}
	return n, err
}

func lastLine(s string) string {
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

func (c *sshConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }

func (c *sshConn) Close() error {
	c.once.Do(func() {
		c.stdin.Close()
		if c.cmd.Process != nil {
			c.cmd.Process.Kill()
		}
		c.stdout.Close()
	})
	return nil
}

func (c *sshConn) LocalAddr() net.Addr              { return sshAddr("local") }
func (c *sshConn) RemoteAddr() net.Addr             { return sshAddr(c.target.String()) }
func (c *sshConn) SetDeadline(time.Time) error      { return nil }
func (c *sshConn) SetReadDeadline(time.Time) error  { return nil }
func (c *sshConn) SetWriteDeadline(time.Time) error { return nil }

type sshAddr string

func (a sshAddr) Network() string { return "ssh" }
func (a sshAddr) String() string  { return string(a) }

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.b.Len() > 8<<10 {
		return len(p), nil
	}
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
