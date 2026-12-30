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

// waitState waits until the host with this id is in state.
func waitState(t *testing.T, d *Directory, id string, state State) Host {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		h, ok := d.Get(id)
		if ok && h.State == state {
			return h
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %+v, want state %d", id, h, state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A renamed host keeps its connection; one taken off the list loses it.
func TestLoadFollowsTheList(t *testing.T) {
	t.Setenv("REX_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ep, _ := fakeRex(t, nil, nil)
	var mu sync.Mutex
	list := []rexapi.Host{
		{ID: "host:1", Label: "studio", Endpoints: []string{ep}},
		{ID: "host:2", Label: "Attic", Endpoints: []string{ep}},
	}
	home, _ := fakeRex(t, nil, func() rexapi.HostList {
		mu.Lock()
		defer mu.Unlock()
		return rexapi.HostList{Hosts: list}
	})
	d := New(rexapi.Server{BaseURL: home}, "", nil, nil)
	defer d.Close()
	d.load()
	studio := waitState(t, d, "host:1", Up)
	attic := waitState(t, d, "host:2", Up)
	if hs := d.Hosts(); len(hs) != 3 || !hs[0].Local || hs[1].Label != "Attic" || hs[2].Label != "studio" {
		t.Fatalf("hosts %+v", hs)
	}
	if h, ok := d.Find("STUDIO"); !ok || h.ID != "host:1" {
		t.Fatalf("Find(STUDIO) = %+v, %v", h, ok)
	}
	if h, ok := d.Find(""); !ok || !h.Local {
		t.Fatalf("Find of no label = %+v, %v", h, ok)
	}

	mu.Lock()
	list = []rexapi.Host{{ID: "host:1", Label: "desk", Endpoints: []string{ep}}}
	mu.Unlock()
	d.load()
	if h, ok := d.Find("desk"); !ok || h.State != Up || h.Client != studio.Client {
		t.Fatalf("renamed host: %+v, %v", h, ok)
	}
	if _, ok := d.Find("studio"); ok {
		t.Fatal("the old label still finds the host")
	}
	if _, ok := d.Get("host:2"); ok || len(d.Hosts()) != 2 {
		t.Fatalf("removed host still listed: %+v", d.Hosts())
	}
	select {
	case <-attic.Client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the removed host's connection is still open")
	}
}

func TestChangedSkipsAKnownHash(t *testing.T) {
	d := New(rexapi.Server{}, "", nil, nil)
	d.hash = "h1"
	for _, c := range []struct {
		hash string
		want int
	}{{"h1", 0}, {"h2", 1}, {"", 1}} {
		d.Changed(c.hash)
		if got := len(d.refresh); got != c.want {
			t.Errorf("Changed(%q): %d refreshes queued, want %d", c.hash, got, c.want)
		}
		select {
		case <-d.refresh:
		default:
		}
	}
}
