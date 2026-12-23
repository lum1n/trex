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

// fakeRex speaks enough rex.control.v1 for a directory: hosts.list and
// server.status.
type fakeRex struct {
	*httptest.Server
	hostID string
	gate   chan struct{} // when set, server.status waits until it closes
	asked  chan struct{} // gets a value for each server.status

	mu    sync.Mutex
	list  *rexapi.HostList // nil: hosts.list fails
	conns []*websocket.Conn
}

func newFakeRex(t *testing.T, hostID string) *fakeRex {
	t.Helper()
	f := &fakeRex{hostID: hostID, asked: make(chan struct{}, 64)}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		f.drop()
		f.Close()
	})
	return f
}

func (f *fakeRex) endpoint() string { return "ws://" + strings.TrimPrefix(f.URL, "http://") }

func (f *fakeRex) setHosts(hash string, hs ...rexapi.Host) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = &rexapi.HostList{Hosts: hs, Hash: hash}
}

// drop cuts every connection, as a server that dies does.
func (f *fakeRex) drop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.CloseNow()
	}
	f.conns = nil
}

func (f *fakeRex) serve(w http.ResponseWriter, r *http.Request) {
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
	f.conns = append(f.conns, c)
	f.mu.Unlock()
	c.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":"rex.control.v1","api_revision":25}`))
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		var req struct{ ID, Method string }
		json.Unmarshal(data, &req)
		res := map[string]any{"type": "response", "id": req.ID}
		switch req.Method {
		case "server.status":
			f.asked <- struct{}{}
			if f.gate != nil {
				<-f.gate
			}
			res["payload"] = rexapi.Status{HostID: f.hostID}
		case "hosts.list":
			f.mu.Lock()
			if f.list != nil {
				res["payload"] = *f.list
			} else {
				res["error"] = rexapi.Error{Code: "unavailable", Message: "no list"}
			}
			f.mu.Unlock()
		}
		b, _ := json.Marshal(res)
		c.Write(ctx, websocket.MessageText, b)
	}
}

// testDirectory is a directory on local, which is its own home. Tests call
// load themselves instead of Start, so each reads the list when it means to.
func testDirectory(t *testing.T, local *fakeRex) *Directory {
	t.Helper()
	t.Setenv("REX_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	d := New(rexapi.Server{BaseURL: local.endpoint()}, local.hostID, nil, nil)
	t.Cleanup(d.Close)
	return d
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func inState(d *Directory, id string, s State) func() bool {
	return func() bool {
		h, ok := d.Get(id)
		return ok && h.State == s
	}
}

func labels(d *Directory) string {
	var s []string
	for _, h := range d.Hosts() {
		s = append(s, h.Key()+"="+h.Label)
	}
	return strings.Join(s, " ")
}

func TestDirectoryConnectsToHosts(t *testing.T) {
	local, studio := newFakeRex(t, "me"), newFakeRex(t, "studio-id")
	local.setHosts("1",
		rexapi.Host{ID: "host:1", Label: "Studio", Endpoints: []string{"unix:///nonexistent/rex.sock", studio.endpoint()}},
		rexapi.Host{ID: "host:2", Label: "attic", Endpoints: []string{"unix:///nonexistent/rex.sock"}},
		rexapi.Host{ID: "host:3", Label: "laptop", HostID: "me", Endpoints: []string{local.endpoint()}},
	)
	d := testDirectory(t, local)
	d.load()
	if got := labels(d); got != "local= host:2=attic host:1=Studio" {
		t.Fatalf("hosts: %s", got)
	}
	waitFor(t, "studio up", inState(d, "host:1", Up))
	waitFor(t, "attic down", inState(d, "host:2", Down))

	h, ok := d.Find("sTUDIO")
	if !ok || h.Client == nil || h.HostID != "studio-id" || h.Endpoint != studio.endpoint() {
		t.Fatalf("studio: %+v", h)
	}
	if h, _ := d.Find("attic"); h.Client != nil || !strings.Contains(h.Err, "no such socket") {
		t.Fatalf("attic: %+v", h)
	}
	if h, ok := d.Find(""); !ok || !h.Local || h.State != Up {
		t.Fatalf("local: %+v", h)
	}
	if _, ok := d.Find("nope"); ok {
		t.Fatal("found nope")
	}
}

// A host whose list entry has no host_id is still recognized as the local
// server once it answers.
func TestDirectoryDropsLocalServerUnderAnotherLabel(t *testing.T) {
	local := newFakeRex(t, "me")
	local.setHosts("1", rexapi.Host{ID: "host:1", Label: "laptop", Endpoints: []string{local.endpoint()}})
	d := testDirectory(t, local)
	d.load()
	waitFor(t, "laptop to go", func() bool { return labels(d) == "local=" })
}

func TestDirectoryFollowsList(t *testing.T) {
	local, one, two := newFakeRex(t, "me"), newFakeRex(t, "one"), newFakeRex(t, "two")
	studio := rexapi.Host{ID: "host:1", Label: "studio", Endpoints: []string{one.endpoint()}}
	local.setHosts("1", studio)
	d := testDirectory(t, local)
	d.load()
	waitFor(t, "studio up", inState(d, "host:1", Up))
	before, _ := d.Get("host:1")

	// A new label alone keeps the connection.
	studio.Label = "den"
	local.setHosts("2", studio)
	d.load()
	if h, _ := d.Get("host:1"); h.Label != "den" || h.Client != before.Client {
		t.Fatalf("renamed: %+v", h)
	}
	// New endpoints replace it.
	studio.Endpoints = []string{two.endpoint()}
	local.setHosts("3", studio)
	d.load()
	waitFor(t, "the new endpoint", func() bool {
		h, _ := d.Get("host:1")
		return h.State == Up && h.HostID == "two"
	})
	// A host that leaves the list goes, and its connection closes.
	h, _ := d.Get("host:1")
	local.setHosts("4")
	d.load()
	if got := labels(d); got != "local=" {
		t.Fatalf("hosts: %s", got)
	}
	waitFor(t, "the connection to close", func() bool { return !alive(h.Client) })
}

// Endpoints that change while the old ones are still being dialed win over
// the old dial's late answer.
func TestDirectoryDropsStaleDial(t *testing.T) {
	local, old, next := newFakeRex(t, "me"), newFakeRex(t, "old"), newFakeRex(t, "next")
	old.gate = make(chan struct{})
	release := sync.OnceFunc(func() { close(old.gate) })
	t.Cleanup(release)
	studio := rexapi.Host{ID: "host:1", Label: "studio", Endpoints: []string{old.endpoint()}}
	local.setHosts("1", studio)
	d := testDirectory(t, local)
	d.load()
	select {
	case <-old.asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the old endpoint wasn't dialed")
	}
	studio.Endpoints = []string{next.endpoint()}
	local.setHosts("2", studio)
	d.load()
	release()
	waitFor(t, "studio up", inState(d, "host:1", Up))
	if h, _ := d.Get("host:1"); h.HostID != "next" || h.Endpoint != next.endpoint() {
		t.Fatalf("connected to %s at %s", h.HostID, h.Endpoint)
	}
}

func TestDirectoryRedialsLostHost(t *testing.T) {
	local, studio := newFakeRex(t, "me"), newFakeRex(t, "studio-id")
	local.setHosts("1", rexapi.Host{ID: "host:1", Label: "studio", Endpoints: []string{studio.endpoint()}})
	d := testDirectory(t, local)
	d.load()
	waitFor(t, "studio up", inState(d, "host:1", Up))
	studio.drop()
	waitFor(t, "studio down", inState(d, "host:1", Down))
	if h, _ := d.Get("host:1"); h.Client != nil || h.Err != "connection lost" {
		t.Fatalf("lost: %+v", h)
	}
	d.load()
	waitFor(t, "studio back", inState(d, "host:1", Up))
	if h, _ := d.Get("host:1"); h.Err != "" {
		t.Fatalf("back with error %q", h.Err)
	}
}

// When the list can't be read the hosts already known stay.
func TestDirectoryKeepsHostsWhenListFails(t *testing.T) {
	local, studio := newFakeRex(t, "me"), newFakeRex(t, "studio-id")
	local.setHosts("1", rexapi.Host{ID: "host:1", Label: "studio", Endpoints: []string{studio.endpoint()}})
	d := testDirectory(t, local)
	d.load()
	waitFor(t, "studio up", inState(d, "host:1", Up))

	local.mu.Lock()
	list := local.list
	local.list = nil
	local.mu.Unlock()
	d.load()
	if got := d.HomeError(); got != "unavailable: no list" {
		t.Fatalf("home error %q", got)
	}
	if !inState(d, "host:1", Up)() {
		t.Fatal("lost studio with the list")
	}
	local.setHosts(list.Hash, list.Hosts...)
	d.load()
	if got := d.HomeError(); got != "" {
		t.Fatalf("home error stayed: %q", got)
	}
}

func TestChangedIgnoresKnownHash(t *testing.T) {
	local := newFakeRex(t, "me")
	local.setHosts("abc")
	d := testDirectory(t, local)
	d.load()
	for _, c := range []struct {
		hash string
		want int
	}{{"abc", 0}, {"def", 1}, {"", 1}} {
		d.Changed(c.hash)
		if got := len(d.refresh); got != c.want {
			t.Errorf("Changed(%q): %d refreshes, want %d", c.hash, got, c.want)
		}
		for len(d.refresh) > 0 {
			<-d.refresh
		}
	}
}
