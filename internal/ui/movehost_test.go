package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
				ID string `json:"id"`
			}
			json.Unmarshal(data, &req)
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
