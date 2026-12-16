// Package rexapi speaks Rex's control protocol (rex.control.v1): one
// WebSocket that carries JSON requests, responses and events.
package rexapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// APIRevision is the control API revision TRex is written for.
const APIRevision = 25

const (
	controlSubprotocol = "rex.control.v1"
	DataSubprotocol    = "rex.data.terminal.v1"
)

// Server says how to reach a Rex server: a Unix socket path or an http(s)/ws(s) base URL.
type Server struct {
	Socket  string    // Unix socket path, if set
	BaseURL string    // ws:// or wss:// base when Socket is empty
	SSH     SSHTarget // a server reached through ssh, when SSH.Host is set
}

// ParseServer turns a -S value into a Server. An empty value finds the local server.
func ParseServer(s string) (Server, error) {
	if s == "" {
		s = os.Getenv("REX_SERVER")
	}
	if s == "" {
		return Server{Socket: defaultSocket()}, nil
	}
	switch {
	case strings.HasPrefix(s, "unix://"):
		// Rex writes unix:// addresses as URLs, so a space in the path
		// (macOS's "Application Support") arrives as %20.
		p := strings.TrimPrefix(s, "unix://")
		if dec, err := url.PathUnescape(p); err == nil {
			p = dec
		}
		return Server{Socket: p}, nil
	case strings.HasPrefix(s, "/"):
		return Server{Socket: s}, nil
	case strings.HasPrefix(s, "ssh://"):
		t, err := parseSSH(s)
		if err != nil {
			return Server{}, err
		}
		return Server{SSH: t}, nil
	case strings.HasPrefix(s, "ws://"), strings.HasPrefix(s, "wss://"):
		return Server{BaseURL: strings.TrimRight(s, "/")}, nil
	case strings.HasPrefix(s, "http://"):
		return Server{BaseURL: "ws://" + strings.TrimRight(strings.TrimPrefix(s, "http://"), "/")}, nil
	case strings.HasPrefix(s, "https://"):
		return Server{BaseURL: "wss://" + strings.TrimRight(strings.TrimPrefix(s, "https://"), "/")}, nil
	case strings.Contains(s, "://"):
		return Server{}, fmt.Errorf("can't read server address %q: TRex doesn't know its scheme", s)
	}
	if _, _, err := net.SplitHostPort(s); err == nil {
		return Server{BaseURL: "ws://" + s}, nil
	}
	return Server{}, fmt.Errorf("can't read server address %q: give a socket path, unix://PATH, or host:port", s)
}

// defaultSocket is where this machine's Rex server listens: under
// $XDG_RUNTIME_DIR, else ~/Library/Application Support on macOS, else
// /run/user/UID.
func defaultSocket() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "rex", "server.sock")
	}
	if runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "rex", "server.sock")
		}
	}
	return filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "rex", "server.sock")
}

// Dial opens a WebSocket at path (such as /api/control) with one subprotocol.
func (s Server) Dial(ctx context.Context, path, subprotocol string) (*websocket.Conn, error) {
	opts := &websocket.DialOptions{Subprotocols: []string{subprotocol}}
	u := s.BaseURL + path
	if s.Socket != "" {
		sock := s.Socket
		opts.HTTPClient = &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		}}
		u = "ws://localhost" + path
	} else if s.SSH.Host != "" {
		t := s.SSH
		opts.HTTPClient = &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return t.dial(ctx)
			},
		}}
		u = "ws://localhost" + path
	}
	if _, err := url.Parse(u); err != nil {
		return nil, err
	}
	c, _, err := websocket.Dial(ctx, u, opts)
	if err != nil {
		return nil, err
	}
	if c.Subprotocol() != subprotocol {
		c.Close(websocket.StatusProtocolError, "subprotocol")
		return nil, fmt.Errorf("server did not accept subprotocol %s", subprotocol)
	}
	return c, nil
}

// Error is a failed method call.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// IsCode reports whether err is a Rex error with this code.
func IsCode(err error, code string) bool {
	var re *Error
	return errors.As(err, &re) && re.Code == code
}

// Event is one server event. Session events are unwrapped: Session is set
// and Type/Payload are the inner event's.
type Event struct {
	Seq     int64
	Session string
	Type    string
	Payload json.RawMessage
}

// BlockEvent is the payload of a block_event.
type BlockEvent struct {
	BlockID     string          `json:"block_id"`
	CreatorName string          `json:"creator_name"`
	Name        string          `json:"name"`
	Payload     json.RawMessage `json:"payload"`
}

type wireMsg struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Seq     int64           `json:"seq"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *Error          `json:"error,omitempty"`

	// welcome
	Protocol string `json:"protocol,omitempty"`
	Limits   struct {
		MaxMessageBytes int `json:"max_message_bytes"`
	} `json:"limits"`
	Client *struct {
		ID             string `json:"id"`
		ReconnectToken string `json:"reconnect_token"`
		Resumed        bool   `json:"resumed"`
	} `json:"client,omitempty"`
	APIRevision int `json:"api_revision"`
}

type result struct {
	seq     int64
	payload json.RawMessage
	err     error
}

// Client is one control connection.
type Client struct {
	Server   Server
	ClientID string
	Info     map[string]string

	conn     *websocket.Conn
	token    string
	maxBytes int
	nextID   atomic.Int64

	mu      sync.Mutex
	pending map[string]chan result
	closed  bool
	err     error

	events chan Event
	done   chan struct{}
}

// Dial connects and completes the hello/welcome exchange.
func Dial(ctx context.Context, srv Server, info map[string]string) (*Client, error) {
	c := &Client{Server: srv, Info: info, events: make(chan Event, 1024)}
	if err := c.connect(ctx, ""); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Client) connect(ctx context.Context, token string) error {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := c.Server.Dial(dctx, "/api/control", controlSubprotocol)
	if err != nil {
		return fmt.Errorf("connect to rex server: %w", err)
	}
	conn.SetReadLimit(64 << 20)
	hello := map[string]any{"type": "hello", "api_revision": APIRevision, "api_min_revision": APIRevision}
	if c.Info != nil {
		hello["client"] = c.Info
	}
	if token != "" {
		hello["reconnect_token"] = token
	}
	b, _ := json.Marshal(hello)
	if err := conn.Write(dctx, websocket.MessageText, b); err != nil {
		conn.CloseNow()
		return err
	}
	_, data, err := conn.Read(dctx)
	if err != nil {
		conn.CloseNow()
		return fmt.Errorf("waiting for welcome: %w", err)
	}
	var w wireMsg
	if err := json.Unmarshal(data, &w); err != nil || w.Type != "welcome" || w.Protocol != controlSubprotocol {
		conn.CloseNow()
		return fmt.Errorf("unexpected first message from server: %.200s", data)
	}
	c.mu.Lock()
	c.conn = conn
	c.maxBytes = w.Limits.MaxMessageBytes
	if w.Client != nil {
		c.ClientID = w.Client.ID
		c.token = w.Client.ReconnectToken
	}
	c.pending = map[string]chan result{}
	c.done = make(chan struct{})
	c.closed = false
	c.err = nil
	c.mu.Unlock()
	go c.readLoop(conn, c.done)
	go c.pingLoop(conn, c.done)
	return nil
}

// Resumed reconnects after the connection dropped, keeping the client.
func (c *Client) Reconnect(ctx context.Context) error {
	c.mu.Lock()
	tok := c.token
	c.mu.Unlock()
	return c.connect(ctx, tok)
}

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done
}

// Err says why the connection ended.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Events delivers events in seq order. It is shared across reconnects.
func (c *Client) Events() <-chan Event { return c.events }

func (c *Client) readLoop(conn *websocket.Conn, done chan struct{}) {
	var err error
	for {
		var data []byte
		_, data, err = conn.Read(context.Background())
		if err != nil {
			break
		}
		var m wireMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "response":
			c.mu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch != nil {
				r := result{seq: m.Seq, payload: m.Payload}
				if m.Error != nil {
					r.err = m.Error
				}
				ch <- r
			}
		case "event":
			ev := Event{Seq: m.Seq}
			var outer struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(m.Payload, &outer) != nil {
				continue
			}
			ev.Type, ev.Payload = outer.Type, outer.Payload
			if outer.Type == "session_event" {
				var se struct {
					SessionID string `json:"session_id"`
					Event     struct {
						Type    string          `json:"type"`
						Payload json.RawMessage `json:"payload"`
					} `json:"event"`
				}
				if json.Unmarshal(outer.Payload, &se) == nil {
					ev.Session, ev.Type, ev.Payload = se.SessionID, se.Event.Type, se.Event.Payload
				}
			}
			c.events <- ev
		}
	}
	c.mu.Lock()
	c.closed = true
	c.err = err
	for id, ch := range c.pending {
		ch <- result{err: fmt.Errorf("connection closed: %w", err)}
		delete(c.pending, id)
	}
	c.mu.Unlock()
	close(done)
}

func (c *Client) pingLoop(conn *websocket.Conn, done chan struct{}) {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err := conn.Ping(ctx)
			cancel()
			if err != nil {
				conn.CloseNow()
				return
			}
		}
	}
}

// Pending is a request whose response hasn't been read yet.
type Pending struct {
	ch <-chan result
}

// Wait waits for the response and decodes it into out (if not nil).
func (p Pending) Wait(ctx context.Context, out any) (seq int64, err error) {
	select {
	case r := <-p.ch:
		if r.err != nil {
			return r.seq, r.err
		}
		if out != nil && len(r.payload) > 0 {
			if err := json.Unmarshal(r.payload, out); err != nil {
				return r.seq, fmt.Errorf("decode response: %w", err)
			}
		}
		return r.seq, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// Send sends a request without waiting. Requests the server runs in order
// keep the order Send was called in.
func (c *Client) Send(method string, payload any) Pending {
	ch := make(chan result, 1)
	id := strconv.FormatInt(c.nextID.Add(1), 10)
	req := map[string]any{"type": "request", "id": id, "method": method}
	if payload != nil {
		req["payload"] = payload
	}
	b, err := json.Marshal(req)
	if err != nil {
		ch <- result{err: err}
		return Pending{ch}
	}
	c.mu.Lock()
	if c.closed || c.conn == nil {
		c.mu.Unlock()
		ch <- result{err: errors.New("not connected")}
		return Pending{ch}
	}
	if c.maxBytes > 0 && len(b) > c.maxBytes {
		c.mu.Unlock()
		ch <- result{err: &Error{Code: "too_large", Message: "request larger than the server's message limit", Status: 413}}
		return Pending{ch}
	}
	c.pending[id] = ch
	conn := c.conn
	// Hold the lock while writing so concurrent Sends keep their order.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err = conn.Write(ctx, websocket.MessageText, b)
	cancel()
	if err != nil {
		delete(c.pending, id)
		c.mu.Unlock()
		ch <- result{err: err}
		return Pending{ch}
	}
	c.mu.Unlock()
	return Pending{ch}
}

// Call sends a request and waits for its response.
func (c *Client) Call(ctx context.Context, method string, payload, out any) error {
	_, err := c.Send(method, payload).Wait(ctx, out)
	return err
}

// CallSeq is Call that also returns the response's seq.
func (c *Client) CallSeq(ctx context.Context, method string, payload, out any) (int64, error) {
	return c.Send(method, payload).Wait(ctx, out)
}

// Close closes the connection with a close frame, which ends the client.
func (c *Client) Close() {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		conn.Close(websocket.StatusNormalClosure, "")
	}
}

// Block calls a block method: method gets session_id, block_id and args.
func (c *Client) Block(ctx context.Context, session, block, method string, args, out any) error {
	p := map[string]any{"session_id": session, "block_id": block}
	if args != nil {
		p["args"] = args
	}
	return c.Call(ctx, method, p, out)
}
