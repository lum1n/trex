// Package hosts follows the Rex servers a device knows by label: it reads
// the host list from the home server, keeps it current with hosts_changed,
// and keeps a control connection to each host so TRex can list and create
// sessions there.
package hosts

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"trex/internal/rexapi"
)

// State is how a host's connection stands.
type State int

const (
	Connecting State = iota
	Up
	Down
)

// Host is a snapshot of one host. Local is the server TRex started on.
type Host struct {
	ID       string // the hosts.list id; "local" for the local server
	Label    string // empty for the local server
	Local    bool
	State    State
	Err      string
	Client   *rexapi.Client // set while Up
	HostID   string         // what the server's own server.status says
	Endpoint string         // the endpoint that answered
	Def      rexapi.Host
}

// Key identifies a host across list refreshes.
func (h *Host) Key() string { return h.ID }

type entry struct {
	Host
	gen     int  // bumped on every dial so a stale dial result is dropped
	dialing bool // a dial is under way
}

// Directory is the set of hosts and their connections.
type Directory struct {
	info    map[string]string
	notify  func()
	local   rexapi.Server // the server TRex started on
	localID string
	home    rexapi.Home

	mu      sync.Mutex
	entries map[string]*entry
	order   []string
	homeErr string
	homeC   *rexapi.Client // the home connection when it isn't the local one
	hash    string
	closed  bool
	refresh chan struct{}
}

// New makes a directory. local is the server TRex started on and
// localHostID its host_id; hosts with that host_id are left out. notify is
// called from any goroutine when something changes. The directory makes
// connections of its own, so its owner may close its own at any time.
func New(local rexapi.Server, localHostID string, info map[string]string, notify func()) *Directory {
	if notify == nil {
		notify = func() {}
	}
	d := &Directory{
		info:    info,
		notify:  notify,
		local:   local,
		localID: localHostID,
		home:    rexapi.FindHome(),
		entries: map[string]*entry{},
		refresh: make(chan struct{}, 1),
	}
	d.entries["local"] = &entry{Host: Host{ID: "local", Local: true, State: Connecting, HostID: localHostID}}
	d.order = []string{"local"}
	return d
}

// LocalHostID is the local server's host_id.
func (d *Directory) LocalHostID() string { return d.localID }

// Start reads the list and connects to every host, then follows changes
// until Close.
func (d *Directory) Start() {
	go d.run()
}

// Close drops every connection the directory made.
func (d *Directory) Close() {
	d.mu.Lock()
	d.closed = true
	var cs []*rexapi.Client
	for _, e := range d.entries {
		if e.Client != nil {
			cs = append(cs, e.Client)
		}
	}
	if d.homeC != nil && !d.isEntryClient(d.homeC) {
		cs = append(cs, d.homeC)
	}
	d.mu.Unlock()
	for _, c := range cs {
		c.Close()
	}
	select {
	case d.refresh <- struct{}{}:
	default:
	}
}

// Refresh reads the list again and redials hosts that are down.
func (d *Directory) Refresh() {
	select {
	case d.refresh <- struct{}{}:
	default:
	}
}

// Hosts lists the hosts: the local server first, then by label.
func (d *Directory) Hosts() []Host {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Host, 0, len(d.order))
	for _, id := range d.order {
		out = append(out, d.entries[id].Host)
	}
	return out
}

// Find returns a host by label, ignoring case; an empty label is the local
// server.
func (d *Directory) Find(label string) (Host, bool) {
	for _, h := range d.Hosts() {
		if h.Local && label == "" || !h.Local && strings.EqualFold(h.Label, label) {
			return h, true
		}
	}
	return Host{}, false
}

// Get returns a host by its ID ("local" for the local server).
func (d *Directory) Get(id string) (Host, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := d.entries[id]; e != nil {
		return e.Host, true
	}
	return Host{}, false
}

// HomeError is why the host list couldn't be read, if it couldn't.
func (d *Directory) HomeError() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.homeErr
}

func (d *Directory) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// isEntryClient reports whether c is some host's connection; d.mu held.
func (d *Directory) isEntryClient(c *rexapi.Client) bool {
	for _, e := range d.entries {
		if e.Client == c {
			return true
		}
	}
	return false
}

// homeClient connects to the home: the local server's connection when the
// home is this machine, else one of its own.
func (d *Directory) homeClient(ctx context.Context) (*rexapi.Client, error) {
	if d.home.Endpoint == "" {
		c, err := d.localClient(ctx)
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		d.homeC = c
		d.mu.Unlock()
		return c, nil
	}
	d.mu.Lock()
	c := d.homeC
	d.mu.Unlock()
	if c != nil && alive(c) {
		return c, nil
	}
	c, _, err := rexapi.DialEndpoints(ctx, []string{d.home.Endpoint}, d.info)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.homeC = c
	d.mu.Unlock()
	go d.drain(c)
	return c, nil
}

// localClient returns the local entry's connection, dialing it if needed.
func (d *Directory) localClient(ctx context.Context) (*rexapi.Client, error) {
	d.mu.Lock()
	e := d.entries["local"]
	c := e.Client
	d.mu.Unlock()
	if c != nil && alive(c) {
		return c, nil
	}
	c, err := rexapi.Dial(ctx, d.local, d.info)
	d.mu.Lock()
	if err != nil {
		e.Client, e.State, e.Err = nil, Down, err.Error()
	} else {
		e.Client, e.State, e.Err = c, Up, ""
	}
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	go d.drain(c)
	return c, nil
}

func alive(c *rexapi.Client) bool {
	select {
	case <-c.Done():
		return false
	default:
		return true
	}
}

func (d *Directory) run() {
	for !d.isClosed() {
		d.load()
		select {
		case <-d.refresh:
		case <-time.After(30 * time.Second):
		}
	}
}

// Changed tells the directory the home's list changed, as a hosts_changed
// event with this hash does.
func (d *Directory) Changed(hash string) {
	d.mu.Lock()
	same := hash != "" && hash == d.hash
	d.mu.Unlock()
	if !same {
		d.Refresh()
	}
}

// load reads the list from the home and reconciles the connections.
func (d *Directory) load() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	d.localClient(ctx)
	var list rexapi.HostList
	c, err := d.homeClient(ctx)
	if err == nil {
		err = c.Call(ctx, "hosts.list", nil, &list)
	}
	d.mu.Lock()
	if err != nil {
		d.homeErr = err.Error()
		d.mu.Unlock()
		d.redialDown()
		d.notify()
		return
	}
	d.homeErr = ""
	d.hash = list.Hash
	want := map[string]bool{"local": true}
	order := []string{"local"}
	for _, def := range Visible(list.Hosts, d.localID) {
		id := KeyOf(def)
		want[id] = true
		order = append(order, id)
		e := d.entries[id]
		if e == nil {
			e = &entry{Host: Host{ID: id, Label: def.Label, State: Connecting, Def: def}}
			d.entries[id] = e
			continue
		}
		changed := !sameEndpoints(e.Def.Endpoints, def.Endpoints)
		e.Label, e.Def = def.Label, def
		if changed {
			// Retire a dial of the old endpoints that is still under way.
			e.gen++
			e.dialing = false
			if e.Client != nil {
				go e.Client.Close()
				e.Client, e.State = nil, Connecting
			}
		}
	}
	for id, e := range d.entries {
		if !want[id] {
			if e.Client != nil && e.Client != d.homeC {
				go e.Client.Close()
			}
			delete(d.entries, id)
		}
	}
	d.order = order
	d.mu.Unlock()
	d.redialDown()
	d.notify()
}

// KeyOf is a host's key in the directory: its ID, or its label when it
// has none.
func KeyOf(h rexapi.Host) string {
	if h.ID != "" {
		return h.ID
	}
	return "label:" + strings.ToLower(h.Label)
}

// Visible is the hosts worth connecting to: all but the local server's
// own entry, sorted by label.
func Visible(hosts []rexapi.Host, localHostID string) []rexapi.Host {
	var out []rexapi.Host
	for _, h := range hosts {
		if localHostID != "" && h.HostID == localHostID {
			continue
		}
		out = append(out, h)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label)
	})
	return out
}

func sameEndpoints(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// redialDown connects to every remote host without a live connection.
func (d *Directory) redialDown() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.entries {
		if e.Local {
			continue
		}
		if e.Client != nil {
			if alive(e.Client) {
				continue
			}
			e.Client, e.State, e.Err = nil, Down, "connection lost"
		}
		if e.dialing {
			continue
		}
		e.gen++
		e.dialing = true
		go d.dial(e.ID, e.gen, e.Def)
	}
}

func (d *Directory) dial(id string, gen int, def rexapi.Host) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, ep, err := rexapi.DialEndpoints(ctx, def.Endpoints, d.info)
	var st rexapi.Status
	if err == nil {
		if err = c.Call(ctx, "server.status", nil, &st); err != nil {
			c.Close()
			c = nil
		}
	}
	d.mu.Lock()
	e := d.entries[id]
	if e != nil && e.gen == gen {
		e.dialing = false
	}
	if e == nil || e.gen != gen || d.closed {
		d.mu.Unlock()
		if c != nil {
			c.Close()
		}
		return
	}
	switch {
	case err != nil:
		e.State, e.Err, e.Client = Down, err.Error(), nil
	case d.localID != "" && st.HostID == d.localID:
		// The list didn't know its host_id, but it is the local server.
		c.Close()
		delete(d.entries, id)
		for i, o := range d.order {
			if o == id {
				d.order = append(d.order[:i:i], d.order[i+1:]...)
				break
			}
		}
	default:
		e.State, e.Err, e.Client, e.HostID, e.Endpoint = Up, "", c, st.HostID, ep
		go d.drain(c)
	}
	d.mu.Unlock()
	d.notify()
}

// drain reads a connection's events so it never stalls, watching the home
// for hosts_changed, and marks the host down when the connection ends.
func (d *Directory) drain(c *rexapi.Client) {
	done := c.Done()
	for {
		select {
		case ev := <-c.Events():
			d.mu.Lock()
			home := c == d.homeC
			d.mu.Unlock()
			if home && ev.Type == "hosts_changed" {
				var p struct {
					Hash string `json:"hash"`
				}
				json.Unmarshal(ev.Payload, &p)
				d.Changed(p.Hash)
			}
		case <-done:
			d.mu.Lock()
			for _, e := range d.entries {
				if e.Client == c {
					e.Client, e.State, e.Err = nil, Down, "connection lost"
				}
			}
			if d.homeC == c {
				d.homeC = nil
			}
			closed := d.closed
			d.mu.Unlock()
			if !closed {
				d.notify()
			}
			return
		}
	}
}
