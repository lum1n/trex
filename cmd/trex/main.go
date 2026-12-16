// Command trex attaches to a Rex session inside a terminal, with tmux's
// interface: pane borders, a status line, prefix keys, choosers and copy mode.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"trex/internal/hosts"
	"trex/internal/pane"
	"trex/internal/rexapi"
	"trex/internal/ui"
)

var version = "0.1.0-dev"

const usage = `trex: a tmux-style terminal client for Rex

Usage:
  trex [attach] [-t SESSION]   attach to SESSION (created if missing),
                               or to the last session, or a new one
  trex new [-s NAME] [-A]      create a session and attach (-A: attach if it exists)
  trex ls [--all]              list sessions (--all: on every host too)
  trex version

Options:
  -S SERVER     Rex server: socket path, unix://PATH, host:port,
                ssh://[USER@]HOST[:PORT] or a host name such as a tailnet
                name (default: $REX_SERVER, else the local server)
  -H LABEL      work on the host LABEL from your home's host list
                (rex hosts), as in trex -H studio -t work
  --own MODE    how to claim panes: take (default) or request
  --layout L    classic, focus, tabs, rail or island (default: $TREX_LAYOUT,
                else classic); C-b L cycles them

The prefix key is ctrl+b. ctrl+b ? lists every binding. Bind keys in Rex's
init.lua with rex.bind; TRex's actions are listed by ` + "`rex keymap`" + ` while it runs.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "trex:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "attach"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("trex "+cmd, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	server := fs.String("S", "", "Rex server address")
	hostLabel := fs.String("H", "", "host label")
	all := fs.Bool("all", false, "list sessions on every host")
	target := fs.String("t", "", "target session")
	name := fs.String("s", "", "new session name")
	attachExisting := fs.Bool("A", false, "attach if the session exists")
	own := fs.String("own", "take", "take or request")
	lay := fs.String("layout", "", "classic, focus, tabs, rail or island")
	block := fs.String("b", "", "block (debug-capture)")
	wait := fs.Duration("wait", 500*time.Millisecond, "how long to read (debug-capture)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if rest := fs.Args(); len(rest) > 0 && cmd == "attach" && (len(args) == 0 || strings.HasPrefix(args[0], "-")) {
		// Options before the command, as in trex -H studio ls.
		cmd = rest[0]
		if err := fs.Parse(rest[1:]); err != nil {
			return err
		}
	}
	if *own != "take" && *own != "request" {
		return fmt.Errorf("--own must be take or request")
	}
	switch cmd {
	case "version", "-V":
		fmt.Println("trex", version)
		return nil
	case "help", "-h":
		fmt.Print(usage)
		return nil
	}

	ctx := context.Background()
	info := map[string]string{"kind": "app", "platform": "linux", "name": "trex", "version": version}
	cands, err := rexapi.Candidates(*server)
	if err != nil {
		return err
	}
	// The local server: the one -S names, or this machine's.
	local, localErr := dialLocal(ctx, *server, info)
	opts := ui.Options{OwnMode: *own, Layout: *lay, Info: info, Local: cands[0]}
	if local != nil {
		defer local.Close()
		opts.Local = local.Server
		var st rexapi.Status
		if local.Call(ctx, "server.status", nil, &st) == nil {
			opts.LocalHostID = st.HostID
			if local.Server.Socket != "" {
				opts.PathHostID = st.HostID
			}
		}
	}

	if cmd == "ls" || cmd == "list" || cmd == "list-sessions" {
		if *all {
			return listAll(ctx, local, localErr, opts.LocalHostID, info)
		}
	}
	api := local
	if *hostLabel != "" && !strings.EqualFold(*hostLabel, "local") {
		def, err := findHost(ctx, local, opts.LocalHostID, info, *hostLabel)
		if err != nil {
			return err
		}
		if def.HostID == "" || def.HostID != opts.LocalHostID {
			c, _, err := rexapi.DialEndpoints(ctx, def.Endpoints, info)
			if err != nil {
				return fmt.Errorf("can't reach %s: %w", def.Label, err)
			}
			defer c.Close()
			api = c
			opts.Host, opts.HostKey = def.Label, hosts.KeyOf(def)
		}
	}
	if api == nil {
		return localErr
	}

	switch cmd {
	case "ls", "list", "list-sessions":
		return list(ctx, api, "")
	case "attach", "a", "attach-session":
		id, err := resolve(ctx, api, *target, true)
		if err != nil {
			return err
		}
		return attach(ctx, api, id, opts)
	case "new", "new-session":
		if *attachExisting && *name != "" {
			if id, err := resolve(ctx, api, *name, false); err == nil && id != "" {
				return attach(ctx, api, id, opts)
			}
		}
		id, err := create(ctx, api, *name)
		if err != nil {
			return err
		}
		return attach(ctx, api, id, opts)
	case "debug-capture":
		return debugCapture(ctx, api, *target, *block, *wait)
	}
	return fmt.Errorf("unknown command %q (try trex help)", cmd)
}

func sessions(ctx context.Context, api *rexapi.Client) ([]rexapi.SessionInfo, error) {
	var res struct {
		Sessions []rexapi.SessionInfo `json:"sessions"`
	}
	err := api.Call(ctx, "session.list", nil, &res)
	return res.Sessions, err
}

func shortID(id string) string {
	s := strings.ReplaceAll(id, "-", "")
	if len(s) > 6 {
		return s[len(s)-6:]
	}
	return s
}

// dialLocal connects to the server -S names, or to this machine's.
func dialLocal(ctx context.Context, server string, info map[string]string) (*rexapi.Client, error) {
	if server == "" {
		srv, err := rexapi.ParseServer("")
		if err != nil {
			return nil, err
		}
		return rexapi.Dial(ctx, srv, info)
	}
	c, _, err := rexapi.DialEndpoints(ctx, []string{server}, info)
	return c, err
}

// hostList reads the hosts from the home server, leaving out the local
// server's own entry.
func hostList(ctx context.Context, local *rexapi.Client, localHostID string, info map[string]string) ([]rexapi.Host, error) {
	home := rexapi.FindHome()
	c := local
	if home.Endpoint != "" {
		hc, _, err := rexapi.DialEndpoints(ctx, []string{home.Endpoint}, info)
		if err != nil {
			return nil, fmt.Errorf("can't reach your home %s: %w", home.Endpoint, err)
		}
		defer hc.Close()
		c = hc
	} else if c == nil {
		return nil, errors.New("can't read the host list: no local server")
	}
	var list rexapi.HostList
	if err := c.Call(ctx, "hosts.list", nil, &list); err != nil {
		return nil, fmt.Errorf("hosts.list: %w", err)
	}
	return hosts.Visible(list.Hosts, localHostID), nil
}

func findHost(ctx context.Context, local *rexapi.Client, localHostID string, info map[string]string, label string) (rexapi.Host, error) {
	list, err := hostList(ctx, local, localHostID, info)
	if err != nil {
		return rexapi.Host{}, err
	}
	h, ok := rexapi.FindHost(list, label)
	if !ok {
		var names []string
		for _, h := range list {
			names = append(names, h.Label)
		}
		if len(names) == 0 {
			return h, fmt.Errorf("no host called %s: the host list is empty (see rex hosts)", label)
		}
		return h, fmt.Errorf("no host called %s (hosts: %s)", label, strings.Join(names, ", "))
	}
	return h, nil
}

// listAll lists the local server's sessions, then each host's, with the
// host's label before each session. A host that can't be reached says why.
func listAll(ctx context.Context, local *rexapi.Client, localErr error, localHostID string, info map[string]string) error {
	if local != nil {
		if err := list(ctx, local, ""); err != nil {
			return err
		}
	} else {
		fmt.Printf("local: unreachable: %v\n", localErr)
	}
	hl, err := hostList(ctx, local, localHostID, info)
	if err != nil {
		return err
	}
	// Connect to every host at once; print in order.
	conns := make([]*rexapi.Client, len(hl))
	errs := make([]error, len(hl))
	var wg sync.WaitGroup
	for i, h := range hl {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			conns[i], _, errs[i] = rexapi.DialEndpoints(dctx, h.Endpoints, info)
		}()
	}
	wg.Wait()
	for i, h := range hl {
		if errs[i] != nil {
			fmt.Printf("%s: unreachable: %v\n", h.Label, errs[i])
			continue
		}
		err := list(ctx, conns[i], h.Label)
		conns[i].Close()
		if err != nil {
			fmt.Printf("%s: %v\n", h.Label, err)
		}
	}
	return nil
}

// list prints a server's sessions, each after "HOST:" when host is set.
func list(ctx context.Context, api *rexapi.Client, host string) error {
	ss, err := sessions(ctx, api)
	if err != nil {
		return err
	}
	prefix := ""
	if host != "" {
		prefix = host + ":"
	}
	if len(ss) == 0 {
		if host != "" {
			fmt.Println(prefix + " no sessions")
		} else {
			fmt.Println("no sessions")
		}
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	for _, s := range ss {
		var v rexapi.View
		n := ""
		// session.view needs an attachment; describe windows only if cheap.
		if err := api.Call(ctx, "session.attach", map[string]any{"session_id": s.SessionID}, &struct {
			View *rexapi.View `json:"view"`
		}{&v}); err == nil {
			n = fmt.Sprintf("%d windows", len(v.Windows))
			api.Call(ctx, "session.detach", map[string]any{"session_id": s.SessionID}, nil)
		}
		fmt.Fprintf(tw, "%s%s:\t%s\t(%s)\n", prefix, s.Label, n, shortID(s.SessionID))
	}
	return tw.Flush()
}

// resolve finds a session by label or ID. With no target it picks the last
// session, or creates one when create is set.
func resolve(ctx context.Context, api *rexapi.Client, target string, create bool) (string, error) {
	ss, err := sessions(ctx, api)
	if err != nil {
		return "", err
	}
	if target == "" {
		if len(ss) > 0 {
			return ss[len(ss)-1].SessionID, nil
		}
		if !create {
			return "", errors.New("no sessions")
		}
		return createSession(ctx, api, "")
	}
	for _, s := range ss {
		if s.Label == target || s.SessionID == target {
			return s.SessionID, nil
		}
	}
	var match []rexapi.SessionInfo
	for _, s := range ss {
		if shortID(s.SessionID) == target || strings.HasPrefix(s.Label, target) {
			match = append(match, s)
		}
	}
	if len(match) == 1 {
		return match[0].SessionID, nil
	}
	if len(match) > 1 {
		return "", fmt.Errorf("%q matches %d sessions", target, len(match))
	}
	if !create {
		return "", fmt.Errorf("can't find session: %s", target)
	}
	return createSession(ctx, api, target)
}

func create(ctx context.Context, api *rexapi.Client, name string) (string, error) {
	return createSession(ctx, api, name)
}

func createSession(ctx context.Context, api *rexapi.Client, label string) (string, error) {
	p := map[string]any{"initial_windows": []any{map[string]any{"layout": rexapi.ShellLayout()}}}
	if label != "" {
		p["label"] = label
	}
	var res struct {
		SessionID string `json:"session_id"`
	}
	if err := api.Call(ctx, "session.create", p, &res); err != nil {
		return "", err
	}
	return res.SessionID, nil
}

func attach(ctx context.Context, api *rexapi.Client, id string, opts ui.Options) error {
	app := ui.New(api, opts)
	msg, err := app.Attach(ctx, id)
	if msg != "" {
		fmt.Println(msg)
	}
	return err
}

// debugCapture mirrors one block for a moment and prints its screen as
// TRex sees it. Tests compare it with `rex capture`.
func debugCapture(ctx context.Context, api *rexapi.Client, target, block string, wait time.Duration) error {
	id, err := resolve(ctx, api, target, false)
	if err != nil {
		return err
	}
	var res struct {
		View rexapi.View `json:"view"`
	}
	if err := api.Call(ctx, "session.attach", map[string]any{"session_id": id}, &res); err != nil {
		return err
	}
	if block == "" {
		w := res.View.ActiveWindow()
		if w == nil {
			return errors.New("session has no windows")
		}
		block = w.FocusedBlockID
	}
	p := pane.Start(api, id, block, func() {})
	time.Sleep(wait)
	ready, _, perr := p.Status()
	text := p.Text()
	p.Close()
	if !ready {
		return fmt.Errorf("pane not ready: %v", perr)
	}
	fmt.Println(text)
	return nil
}
