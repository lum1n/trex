# TRex

A tmux-style terminal client for [Rex](https://superlogical.com). `trex`
attaches to a Rex session inside any terminal and gives it tmux's interface:
pane borders, a status line, `ctrl+b` prefix keys, session and window
choosers, copy mode and a command prompt. Sessions, windows and panes live on
the Rex server; TRex only shows and drives them.

## Build

Needs Go, zig ≥ 0.17 (to build libghostty-vt, the terminal emulator Rex
itself uses) and pkg-config (cgo uses it to find libghostty-vt).

```sh
make deps         # optional: installs zig and pkgconf with Homebrew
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
trex -S ssh://me@studio  # another server, over ssh
```

TRex follows your hosts, the other Rex servers you know by label (`rex
hosts`). It reads them from your home server (`rex home`; this machine
unless you chose another) and keeps up as hosts are added or removed. It
connects to each by trying its endpoints in order: Unix sockets, `host:port`,
`ssh://[USER@]HOST[:PORT][/SOCKET]`, or a name such as a tailnet name, tried
as `https://NAME`, then port 7297. `-S` takes the same forms. For an `ssh://`
host TRex runs `ssh` with your ssh config and keys (no password prompts, since
it owns the terminal) and talks to the server through `rex __internal
dial-stdio` on the host, at its default socket unless the address ends in the
path of another. A host with the local server's own `host_id` is left out.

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
name that matches nothing offers to create it). It is also a sessionizer:
when the filter matches fewer than three sessions, it lists directories
too, from the directories of your panes and the subdirectories of
`TREX_PROJECTS` (a `:`-separated list, `~/repos` by default). ↵ on one
switches to the session named after the directory, or makes it with its
shell started there; directories belong to the server TRex is connected to.
`C-b w` opens it on the current session's next window. With hosts, the
switcher groups sessions by host, the local server first and then by label;
a host it can't reach is greyed out with the error. A typed name is offered
as a new session on each reachable host, and `:new-session -H studio -s
NAME` makes one there. Choosing a session on another host moves TRex's
connection to that server, with its own key bindings, reconnects and theme,
and the status line shows the host before the session, as `studio:work`.
Paths of panes on another host are never looked up here, so they show no
git branch. Windows without a label of their own are
named `DIR - PROGRAM` after their focused pane, such as `trex - nvim`.

`C-b space` opens the command palette: every TRex action and every action
the server offers (from `init.lua` or a block), with its category and the
key bound to it, under the same fuzzy filter. ↵ runs the selected action;
one that needs arguments, such as Select Window, opens the command prompt
with its command typed for you to finish.

In the switcher and the palette, `^J`/`^K` or `^N`/`^P` move the selection
like ↓/↑, PgUp/PgDn move it by a page, and Home/End go to the first and last
row. `^H`/`^L` pick a window in the switcher, like ←/→. These `ctrl` letters
work even when you have bound a key sequence that starts with one.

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

The hint panel and toasts show in every layout but `classic`; `C-b a` works
in all of them.

Colors come from your terminal's theme. TRex picks no hues for
decoration: emphasis is bold, pills are reverse video (your foreground and
background swapped), quiet text uses the theme's muted color (palette 8), and
only meaningful states have color, from the theme's palette: yellow when
something waits for you, red for errors, green when work is done. Set
`TREX_ACCENT` for an accent: `cursor` (your terminal's cursor color), a
palette number, or `#rrggbb`.

`TREX_DIM=1` (or `:set dim on`, `:set dim off`) draws panes without focus
faint, keeping their own colors. It is off by default, and never dims a
pane in copy mode or while `C-b q`, the switcher or a picker is showing
panes.

`C-b u` (`client.hints`, or `:hints`) labels the URLs, paths (with
`:line`), git hashes, IP addresses and `localhost:PORT`s on the focused
pane's screen with one or two letters, nearest the cursor first. Type a label
to copy the match (OSC 52, as copy mode does); type it in capitals to open
it: URLs, addresses and ports with `xdg-open` (`open` on macOS), paths in
`$EDITOR +line` in a new split, in the pane's directory. A hash has nothing to
open, so it is copied either way. Esc cancels.

`rex actions -C <trex client>` lists TRex's actions, and
`rex do -C <trex client> pane.split direction=down` runs one. `C-b R` enters
a `resize` mode (arrows or hjkl, Esc to leave). `:float-pane` moves a pane
into a floating layer; `:join-pane -t N` moves it into window N.

`C-b <` and `C-b >` (`window.move` with `direction = "left"` or `"right"`)
move the active window one place along the window list, wrapping at the
ends. `:move-window -t N` moves it to index N, `:swap-window -t N` swaps it
with window N, and `-t -1`/`-t +1` (or `-L`/`-R`) move it one place. In the
`tabs` and `rail` layouts you can also drag a window to a new place: hold the
mouse button on it and let go over the window whose place it should take.

New panes (`C-b %`, `C-b "`), new windows (`C-b c`) and `C-b !` start their
shell in the focused pane's directory, or in your home directory when that
directory is unknown or the pane runs on another host. The `pane.split`,
`window.new` and `pane.break` actions take `cwd = "home"` to always start in
the home directory:

```lua
rex.bind("ctrl+b>shift+c", "window.new", { cwd = "home" })
```

``C-b ` `` (action `pane.popup`, `:display-popup`) toggles a scratch shell
that floats over the window. Each session has one, and it opens in the
focused pane's directory. When the popup has focus, ``C-b ` `` hides it;
otherwise it shows the popup and focuses it, bringing it to the current
window if it was in another one. Hiding only minimizes its layer, so the
shell keeps running and comes back with its screen and scrollback as you
left them. After a restart TRex finds the popup again by its label, `popup`.

`:sync` (action `window.sync`, or tmux's `:setw synchronize-panes [on|off]`)
toggles synchronize-panes for the current window: what you type and paste
goes to every tiled pane in it, and every layout shows a ⇉ SYNC badge while
it is on. The focused pane gets input as usual; the others get it written to
their terminal, encoded for each one's modes. Typing in a floating pane or
the popup stays in that pane.

When a pane's program exits and the pane stays open, it shows `exited N ·
r rerun · x close`: in its top border in the `focus` layout, over its bottom
line otherwise. With the pane focused, `r` (action `pane.respawn`,
`:respawn-pane`) starts the program again in the same place: the command
Rex's Program Resume chose for the terminal, such as `claude --resume ID`,
or else a new shell, in the same directory. TRex asks first if Rex doesn't
trust the command. `x` closes the pane. `:respawn-pane -k` also replaces a
pane whose program still runs.

`C-b e` (action `pane.edit_scrollback`, `:edit-scrollback`) opens the
focused pane's screen and scrollback as plain text in `$VISUAL` or
`$EDITOR`, in a floating pane over the window: trailing spaces trimmed and
wrapped lines joined, so each line is one the program wrote. The text goes
to a temp file that is deleted when the editor exits, and the pane closes
with it. It needs a server on this machine, since the editor opens a file
TRex writes.

`C-b /` (action `client.search_all`, `:search-all [-a] [QUERY]`) searches
the screen and scrollback of every pane in the session. Type a query; Tab
switches between this session and all sessions (`scope=all`, or `-a`), and
TRex remembers which you used last. The query ignores case unless it has a
capital letter. Hits are listed as `session › window › pane: line`. Enter
goes to that pane and opens copy mode at the line with the match selected,
so `y` copies it and `n`/`N` find the next match. In the list, Tab searches
again in the other scope and `/` starts a new search.

TRex answers `rex.ui.input` and `rex.ui.pick` questions from `init.lua`
actions, and gives each pane the outer terminal's colors, so programs that
ask for the background color get the real one.

When the connection to the server drops, TRex keeps showing the last frame
with a `reconnecting… (attempt N)` pill at the top and retries for about
90 seconds. `C-b d` still detaches meanwhile. Once it is back, the panes
pick up where they left off.

Set `TREX_LOG=/path` to log actions and errors. `go run ./tools/sockproxy
LISTEN.sock TARGET.sock` sits between TRex and a server; `kill -USR1` on it
drops every connection, to test reconnecting.
