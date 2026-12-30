package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"trex/internal/hosts"
	"trex/internal/rexapi"
)

// fakeRex is a Rex server that answers every request with an empty view.
type fakeRex struct {
	*httptest.Server
	mu     sync.Mutex
	down   bool
	hellos int
	conns  []*websocket.Conn
	calls  []string // "method session_id", in the order they arrived
}

func newFakeRex(t *testing.T) *fakeRex {
	f := &fakeRex{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		down := f.down
		f.mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"rex.control.v1"}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := context.Background()
		if _, _, err := c.Read(ctx); err != nil {
			return
		}
		f.mu.Lock()
		f.hellos++
		f.conns = append(f.conns, c)
		f.mu.Unlock()
		c.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":"rex.control.v1","client":{"id":"client:1","reconnect_token":"tok"},"api_revision":25}`))
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID      string `json:"id"`
				Method  string `json:"method"`
				Payload struct {
					SessionID string `json:"session_id"`
				} `json:"payload"`
			}
			json.Unmarshal(data, &req)
			f.mu.Lock()
			f.calls = append(f.calls, req.Method+" "+req.Payload.SessionID)
			f.mu.Unlock()
			c.Write(ctx, websocket.MessageText, []byte(`{"type":"response","id":"`+req.ID+`","seq":1,"payload":{"view":{}}}`))
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeRex) dial(t *testing.T) *rexapi.Client {
	t.Helper()
	c, err := rexapi.Dial(context.Background(), rexapi.Server{BaseURL: "ws" + strings.TrimPrefix(f.URL, "http")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// drop ends every connection and refuses new ones.
func (f *fakeRex) drop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = true
	for _, c := range f.conns {
		c.CloseNow()
	}
}

func (f *fakeRex) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hellos
}

func (a *App) runCalls(d time.Duration) {
	end := time.After(d)
	for {
		select {
		case fn := <-a.calls:
			fn()
		case <-end:
			return
		}
	}
}

// Moving to another host while the old one is being retried ends the
// retries: they must not reconnect the new host's live connection.
func TestMoveToStopsReconnect(t *testing.T) {
	old, next := newFakeRex(t), newFakeRex(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := New(old.dial(t), Options{})
	a.ctx, a.sessionID, a.view = ctx, "session:old", &rexapi.View{}
	old.drop()
	<-a.api.Done()
	a.startReconnect()
	a.runCalls(50 * time.Millisecond) // the first retry fails

	c := next.dial(t)
	defer c.Close()
	a.moveTo(c, hosts.Host{ID: "host:next", Label: "next"}, "session:new", "")
	if a.reconnecting != 0 {
		t.Errorf("still reconnecting (attempt %d) on the new host", a.reconnecting)
	}
	a.runCalls(time.Second)
	if n := next.count(); n != 1 {
		t.Errorf("the new host got %d connections, want 1", n)
	}
	if a.api != c || a.sessionID != "session:new" {
		t.Errorf("on session %s", a.sessionID)
	}
}

// A reconnect may get a new client on the server, which hasn't attached to
// every session yet.
func TestReconnectedAttachesAllAgain(t *testing.T) {
	f := newFakeRex(t)
	a := New(f.dial(t), Options{})
	defer a.api.Close()
	a.ctx, a.sessionID, a.view = context.Background(), "session:1", &rexapi.View{}
	a.attachedAll = true
	a.reconnected()
	if a.attachedAll {
		t.Error("attachedAll survived a reconnect")
	}
}

// A view asked for before a switch must not replace the new session's.
func TestFetchViewDropsOldSessionsView(t *testing.T) {
	f := newFakeRex(t)
	a := New(f.dial(t), Options{})
	defer a.api.Close()
	a.sessionID, a.view = "session:old", &rexapi.View{}
	a.fetchView()
	want := &rexapi.View{Label: "new"}
	a.sessionID, a.view = "session:new", want
	(<-a.calls)()
	if a.view != want {
		t.Errorf("the old session's view replaced the new one's: %+v", a.view)
	}
	if a.fetching {
		t.Error("still fetching")
	}
}

// Picking another session while the connection is down fails, but TRex
// stays and keeps reconnecting.
func TestSwitchWhileReconnectingStays(t *testing.T) {
	f, next := newFakeRex(t), newFakeRex(t)
	a := New(f.dial(t), Options{})
	a.sessionID, a.view = "session:old", &rexapi.View{}
	f.drop()
	<-a.api.Done()
	a.reconnecting = 1
	stays := func(what string) {
		t.Helper()
		select {
		case <-a.quit:
			t.Errorf("%s: TRex left: %q", what, a.exitMsg)
		default:
		}
		if a.sessionID != "session:old" || a.reconnecting != 1 {
			t.Errorf("%s: on %s, reconnecting %d", what, a.sessionID, a.reconnecting)
		}
	}
	a.switchSession("session:new")
	stays("switchSession")
	old, c := a.api, next.dial(t)
	next.drop()
	<-c.Done()
	a.moveTo(c, hosts.Host{ID: "host:next", Label: "next"}, "session:new", "")
	stays("moveTo")
	if a.api != old {
		t.Error("moveTo kept the connection that failed")
	}
}

// Closing the switcher detaches from the sessions it previewed before
// anything else is sent, since TRex may attach to one of them next.
func TestSwitcherCloseDetachesFirst(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	f := newFakeRex(t)
	a := New(f.dial(t), Options{})
	defer a.api.Close()
	a.sessionID, a.view = "session:old", &rexapi.View{}
	sw := &switcher{attached: map[string]*rexapi.Client{a.hostKey + "\x00session:new": a.api}}
	a.overlay = sw
	sw.close(a)
	a.switchSession("session:new")
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 || f.calls[0] != "session.detach session:new" {
		t.Errorf("calls %q, want the preview's detach first", f.calls)
	}
}
