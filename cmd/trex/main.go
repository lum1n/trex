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
	"text/tabwriter"
	"time"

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
  trex ls                      list sessions
  trex version

Options:
  -S SERVER     Rex server: socket path, unix://PATH or host:port
                (default: $REX_SERVER, else the local server)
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

	srv, err := rexapi.ParseServer(*server)
	if err != nil {
		return err
	}
	ctx := context.Background()
	api, err := rexapi.Dial(ctx, srv, map[string]string{"kind": "app", "platform": "linux", "name": "trex", "version": version})
	if err != nil {
		return err
	}
	defer api.Close()

	switch cmd {
	case "ls", "list", "list-sessions":
		return list(ctx, api)
	case "attach", "a", "attach-session":
		id, err := resolve(ctx, api, *target, true)
		if err != nil {
			return err
		}
		return attach(ctx, api, id, *own, *lay)
	case "new", "new-session":
		if *attachExisting && *name != "" {
			if id, err := resolve(ctx, api, *name, false); err == nil && id != "" {
				return attach(ctx, api, id, *own, *lay)
			}
		}
		id, err := create(ctx, api, *name)
		if err != nil {
			return err
		}
		return attach(ctx, api, id, *own, *lay)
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

func list(ctx context.Context, api *rexapi.Client) error {
	ss, err := sessions(ctx, api)
	if err != nil {
		return err
	}
	if len(ss) == 0 {
		fmt.Println("no sessions")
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
		fmt.Fprintf(tw, "%s:\t%s\t(%s)\n", s.Label, n, shortID(s.SessionID))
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

func attach(ctx context.Context, api *rexapi.Client, id, own, lay string) error {
	app := ui.New(api, ui.Options{OwnMode: own, Layout: lay})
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
