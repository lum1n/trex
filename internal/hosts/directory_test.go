package hosts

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

	"trex/internal/rexapi"
)

// fakeRex answers hosts.list with list() and everything else with {}. It
// holds the welcome until gate closes, when gate is set.
func fakeRex(t *testing.T, gate chan struct{}, list func() rexapi.HostList) (endpoint string, dialed chan struct{}) {
	dialed = make(chan struct{}, 16)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"rex.control.v1"}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := context.Background()
		if _, _, err := c.Read(ctx); err != nil {
			return
		}
		dialed <- struct{}{}
		if gate != nil {
			<-gate
		}
		c.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":"rex.control.v1","api_revision":25}`))
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var req struct{ ID, Method string }
			json.Unmarshal(data, &req)
			payload := []byte("{}")
			if req.Method == "hosts.list" && list != nil {
				payload, _ = json.Marshal(list())
			}
			c.Write(ctx, websocket.MessageText, []byte(`{"type":"response","id":"`+req.ID+`","seq":1,"payload":`+string(payload)+`}`))
		}
	}))
	t.Cleanup(s.Close)
	return "ws" + strings.TrimPrefix(s.URL, "http"), dialed
}

// A dial to a host's old endpoints that finishes after they changed must
// not become the host's connection.
func TestEndpointsChangeWhileDialing(t *testing.T) {
	t.Setenv("REX_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	gate := make(chan struct{})
	openGate := sync.OnceFunc(func() { close(gate) })
	defer openGate()
	oldEP, oldDialed := fakeRex(t, gate, nil)
	newEP, _ := fakeRex(t, nil, nil)
	var mu sync.Mutex
	ep := oldEP
	home, _ := fakeRex(t, nil, func() rexapi.HostList {
		mu.Lock()
		defer mu.Unlock()
		return rexapi.HostList{Hosts: []rexapi.Host{{ID: "host:1", Label: "studio", Endpoints: []string{ep}}}}
	})
	d := New(rexapi.Server{BaseURL: home}, "", nil, nil)
	defer d.Close()
	d.load()
	<-oldDialed
	mu.Lock()
	ep = newEP
	mu.Unlock()
	d.load()
	openGate()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if h, _ := d.Get("host:1"); h.State == Up {
			if h.Endpoint != newEP {
				t.Fatalf("connected to %s, the old endpoint", h.Endpoint)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never connected")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The old dial's result, arriving late, changes nothing.
	time.Sleep(50 * time.Millisecond)
	if h, _ := d.Get("host:1"); h.State != Up || h.Endpoint != newEP {
		t.Fatalf("after the old dial ended: %+v", h)
	}
}
