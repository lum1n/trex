package rexapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// DefaultPort is the port Rex listens on when an address names only a host,
// such as a tailnet name.
const DefaultPort = "7297"

// Host is one entry of hosts.list: another Rex server, by label.
type Host struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Endpoints []string `json:"endpoints"`
	HostID    string   `json:"host_id"`
	Icon      string   `json:"icon"`
}

// HostList is the result of hosts.list.
type HostList struct {
	Hosts []Host `json:"hosts"`
	Hash  string `json:"hash"`
}

// Status is the part of server.status TRex reads.
type Status struct {
	HostID     string `json:"host_id"`
	InstanceID string `json:"instance_id"`
}

// Candidates turns an endpoint, in any form -S accepts, into the servers to
// try for it, in order. A bare name, such as a tailnet name, may be served
// over TLS on 443 or on Rex's port, so it has several, as rex probes them.
func Candidates(endpoint string) ([]Server, error) {
	s := strings.TrimSpace(endpoint)
	if s == "" {
		srv, err := ParseServer("")
		return []Server{srv}, err
	}
	if srv, err := ParseServer(s); err == nil {
		if srv.BaseURL != "" && !strings.Contains(s, "://") {
			// host:port: plain first, as TRex always did, then TLS.
			return []Server{srv, {BaseURL: "wss://" + s}}, nil
		}
		return []Server{srv}, nil
	}
	if !validHostname(s) {
		return nil, fmt.Errorf("can't read server address %q: give a socket path, unix://PATH, host:port or a host name", s)
	}
	return []Server{
		{BaseURL: "wss://" + s},
		{BaseURL: "wss://" + net.JoinHostPort(s, DefaultPort)},
		{BaseURL: "ws://" + net.JoinHostPort(s, DefaultPort)},
	}, nil
}

func validHostname(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}

// DialEndpoints connects to the first endpoint that answers, trying each in
// order. It returns the endpoint that worked, or every endpoint's error.
func DialEndpoints(ctx context.Context, endpoints []string, info map[string]string) (*Client, string, error) {
	if len(endpoints) == 0 {
		return nil, "", errors.New("no endpoints")
	}
	var errs []string
	for _, ep := range endpoints {
		cands, err := Candidates(ep)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		for _, srv := range cands {
			if srv.Socket != "" {
				if _, err := os.Stat(srv.Socket); err != nil {
					// A socket of another device, such as an ssh -L forward's
					// local end: skip it without waiting.
					errs = append(errs, fmt.Sprintf("%s: no such socket", ep))
					continue
				}
			}
			c, err := Dial(ctx, srv, info)
			if err == nil {
				return c, ep, nil
			}
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			errs = append(errs, fmt.Sprintf("%s: %s", ep, shortErr(err)))
		}
	}
	return nil, "", errors.New(strings.Join(dedupe(errs), "; "))
}

// shortErr drops the wrapping that makes a dial error long.
func shortErr(err error) string {
	s := err.Error()
	s = strings.TrimPrefix(s, "connect to rex server: ")
	s = strings.TrimPrefix(s, "failed to WebSocket dial: ")
	s = strings.TrimPrefix(s, "failed to send handshake request: ")
	if i := strings.LastIndex(s, ": dial "); i >= 0 {
		s = s[i+2:]
	}
	// "dial tcp 10.0.0.2:7297: connect: ..." says the address twice.
	if rest, ok := strings.CutPrefix(s, "dial tcp"); ok {
		if i := strings.Index(rest, ": "); i >= 0 {
			s = rest[i+2:]
		}
	}
	return s
}

func dedupe(ss []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Home is the server this device follows for its hosts.
type Home struct {
	Endpoint string // empty: this machine's own server
	HostID   string
	Label    string
}

// FindHome reads the home as rex does: $REX_HOME, else home.json in Rex's
// state directory, else this machine.
func FindHome() Home {
	if ep := strings.TrimSpace(os.Getenv("REX_HOME")); ep != "" {
		return Home{Endpoint: ep}
	}
	b, err := os.ReadFile(filepath.Join(stateDir(), "home.json"))
	if err != nil {
		return Home{}
	}
	var h struct {
		Endpoint string `json:"endpoint"`
		HostID   string `json:"host_id"`
		Label    string `json:"label"`
	}
	if json.Unmarshal(b, &h) != nil {
		return Home{}
	}
	return Home{Endpoint: h.Endpoint, HostID: h.HostID, Label: h.Label}
}

func stateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "rex")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "rex")
}

// FindHost picks a host by label, ignoring case, as Rex compares labels.
func FindHost(hosts []Host, label string) (Host, bool) {
	for _, h := range hosts {
		if strings.EqualFold(h.Label, label) {
			return h, true
		}
	}
	return Host{}, false
}
