# TRex

A tmux-style terminal client for [Rex](https://superlogical.com). `trex`
attaches to a Rex session inside any terminal and gives it tmux's interface:
pane borders, a status line, `ctrl+b` prefix keys, session and window
choosers, copy mode and a command prompt. Sessions, windows and panes live on
the Rex server; TRex only shows and drives them.

## Build

Needs Go and zig ≥ 0.17 (to build libghostty-vt, the terminal emulator Rex
itself uses).

```sh
make build        # builds libghostty-vt once, then bin/trex
make test         # unit tests
make integration  # against a throwaway Rex server, never your own
```

## Use

```sh
trex                 # attach to the last session, or make one
trex -t work         # attach to "work", creating it if missing
trex new -s scratch  # make a session and attach
trex ls
trex ls --all        # also every host's sessions, as studio:work
trex -H studio -t work   # attach to "work" on the host "studio"
trex -S host:7000    # another server
```

TRex follows your hosts, the other Rex servers you know by label (`rex
hosts`). It reads them from your home server (`rex home`; this machine
unless you chose another) and keeps up as hosts are added or removed. It
connects to each by trying its endpoints in order: Unix sockets, `host:port`,
or a name such as a tailnet name, tried as `https://NAME`, then port 7297.
A host with the local server's own `host_id` is left out.

Keys are tmux's defaults (`ctrl+b ?` lists them). They are TRex's default
layer in Rex's keymap, so `rex.bind` and `rex.unbind` in `init.lua` override
them. Rex spells a shifted symbol as shift plus its key, so tmux's `%` is
`ctrl+b>shift+5`:

```lua
rex.unbind("ctrl+b>shift+5")
rex.bind("ctrl+b>v", "pane.split", { direction = "right" })
```

`C-b s` opens the switcher: a panel over your session with every session,
a fuzzy filter, and a live miniature of the selected session's window
(←/→ picks among its windows, ↵ goes there, ^R renames, ^X kills; typing a
name that matches nothing offers to create it). `C-b w` opens it on the
current session's next window. With hosts, the switcher groups sessions by
host, the local server first and then by label; a host it can't reach is
greyed out with the error. A typed name is offered as a new session on each
reachable host, and `:new-session -H studio -s NAME` makes one there.
Choosing a session on another host moves TRex's connection to that server,
with its own key bindings, reconnects and theme, and the status line shows
the host before the session, as `studio:work`. Paths of panes on another
host are never looked up here, so they show no git branch. Windows without a label of their own are
named `DIR - PROGRAM` after their focused pane, such as `trex - nvim`.

The status line shows the session and windows as pills, and badges from
what Rex knows about each pane: a spinner (with a percentage) while a program
reports it is working (OSC 7501, or an OSC 9;4 progress bar), ● when it is
blocked waiting for you, ✗ on error, ✓ when work finished in a window you
aren't looking at, ! for a bell, ⤢ when zoomed, and a dev server's port. On
the right: the prefix and mode, the focused pane's directory and git branch,
and the time. `TREX_GLYPHS=nerd` uses rounded powerline edges if your font
has them.

TRex has five layouts for its own chrome; `C-b L` cycles them, `:layout
NAME` picks one, and `--layout NAME` or `TREX_LAYOUT` sets the first:

- `classic`: the status line above.
- `focus`: no bar. Each pane names itself in its top border (program,
  directory, branch, status), the top right says where you are, a hint panel
  lists the next keys when you pause after the prefix, toasts say when a pane
  needs you, and `C-b a` jumps to it.
- `tabs`: a browser-like tab strip on top.
- `rail`: a sidebar of windows, the active window's panes, and context.
- `island`: one floating pill in a corner that dodges the cursor.

The hint panel, toasts and `C-b a` work in every layout but `classic`.

Colors come from your terminal's theme. TRex picks no hues for
decoration: emphasis is bold, pills are reverse video (your foreground and
background swapped), quiet text uses the theme's muted color (palette 8), and
only meaningful states have color, from the theme's palette: yellow when
something waits for you, red for errors, green when work is done. Set
`TREX_ACCENT` for an accent: `cursor` (your terminal's cursor color), a
palette number, or `#rrggbb`.

`rex actions -C <trex client>` lists TRex's actions, and
`rex do -C <trex client> pane.split direction=down` runs one. `C-b R` enters
a `resize` mode (arrows or hjkl, Esc to leave). `:float-pane` moves a pane
into a floating layer; `:join-pane -t N` moves it into window N.

``C-b ` `` (action `pane.popup`, `:display-popup`) toggles a scratch shell
that floats over the window. Each session has one, and it opens in the
focused pane's directory. When the popup has focus, ``C-b ` `` hides it;
otherwise it shows the popup and focuses it, bringing it to the current
window if it was in another one. Hiding only minimizes its layer, so the
shell keeps running and comes back with its screen and scrollback as you
left them. After a restart TRex finds the popup again by its label, `popup`.

When a pane's program exits and the pane stays open, it shows `exited N ·
r rerun · x close`: in its top border in the `focus` layout, over its bottom
line otherwise. With the pane focused, `r` (action `pane.respawn`,
`:respawn-pane`) starts the program again in the same place: the command
Rex's Program Resume chose for the terminal, such as `claude --resume ID`,
or else a new shell, in the same directory. TRex asks first if Rex doesn't
trust the command. `x` closes the pane. `:respawn-pane -k` also replaces a
pane whose program still runs.

TRex answers `rex.ui.input` and `rex.ui.pick` questions from `init.lua`
actions, and gives each pane the outer terminal's colors, so programs that
ask for the background color get the real one.

Set `TREX_LOG=/path` to log actions and errors. `go run ./tools/sockproxy
LISTEN.sock TARGET.sock` sits between TRex and a server; `kill -USR1` on it
drops every connection, to test reconnecting.
