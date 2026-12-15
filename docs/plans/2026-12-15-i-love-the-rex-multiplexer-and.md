# TRex: a tmux-style terminal client for Rex

## Context

Rex (Superlogical, `rex 0.1.0-snapshot.2683`, API revision 25) keeps sessions, windows and
blocks (panes) on a server, but the only interactive client is the GUI Rex.app. On this Linux
machine there is no way to *look at* a Rex session from a terminal. TRex is a new terminal client:
`trex` attaches to a Rex session inside any terminal and gives it tmux's interface (pane borders,
status line, prefix-key bindings, choosers, copy mode). It is not a fork of Rex or tmux.

Decisions made with the user: attach client only (no tmux CLI shim), written in Go, key bindings
come from Rex's keymap (`init.lua`), with tmux's defaults shipped as TRex's default layer.

## What the investigation established

- **The client protocol is documented by the server itself**: `GET /llms.txt` and `/api/help` on
  `unix:///run/user/1000/rex/server.sock` (copy in `/tmp/trex-probe/llms.txt`, 5.9k lines).
  - Control: WebSocket `/api/control`, subprotocol `rex.control.v1`, JSON `hello` → `welcome`,
    then `request`/`response`/`event` with `seq` for merging results with events.
  - Data: `data.connect` ticket → WebSocket `/api/data`, subprotocol `rex.data.terminal.v1`,
    17-byte binary HELLO, 32-byte WELCOME (reconnect token + channel nonce), RESUME on drop.
- **Verified by a read-only probe** against the live `pane` session: hello/welcome,
  `session.attach` (returns the view), `com.superlogical.terminal.size`, `data.connect`, and a
  data stream. The stream is a binary `GHOSTSNP` snapshot (2153 bytes for a 200x54 screen),
  then `ESC _ rex1;<nonce>;{"type":"resize",...} ESC \`, then live program output.
- **Layout needs no tree maths**: `session.view` gives each window's layers with a `layout` whose
  nodes carry normalized `rect: [x, y, w, h]`; floating layers have `bounds`.
- **Everything tmux does maps to an existing method**: `session.new_split`, `new_window`,
  `focus_direction`, `focus_next_window`, `zoom_block`, `resize_pane`, `swap_blocks`,
  `close_window`, `block.close`, `set_window_label`, `set_label`, `session.list`/`create`,
  `transfer_window`, `float_block`, `client.undo_close`.
- **Sizing**: a terminal follows its owner. TRex claims panes with `session.own_block` and sets
  each one's size with `com.superlogical.terminal.resize`.
- **Input**: `client.key` takes a structured key (plus `prefix` for sequences such as
  `ctrl+b` then `x`) and gives Lua bindings first chance; `block.event` carries paste, mouse,
  wheel and focus; `com.superlogical.terminal.write` types raw bytes.
- **Keymap**: `client.keymap` takes the client's own action list and binding layers and returns
  the merged result with `init.lua` on top; it supports key sequences and modes (e.g. `resize`).
- **Reported by web research, not yet verified by me** (Phase 0 checks them):
  - `GHOSTSNP` is upstream Ghostty (MIT, `src/terminal/snapshot/`, spec `snapshot.ksy`), decodable
    through libghostty-vt's C API (`ghostty_snapshot_decoder_*`).
  - `go.mitchellh.com/libghostty` (cgo, MIT, v0 pseudo-versions) wraps Terminal, dirty-tracked
    render state, key and mouse encoders and the snapshot decoder.
  - Rex's Go SDK (`go.superlogical.com/rex/sdk`) is not publicly fetchable, so TRex writes its
    own client. `go list` here confirmed the module path does not resolve.
- Local toolchain: Go 1.27.4, zig 0.17.1, `libghostty-vt` 1.0.2 installed with pkg-config files.
  The `rex` binary itself links `libghostty` (it contains `libghostty.snapshotReaderDecoder`).

## Approach

One Go binary, `trex`, with three layers. The emulator is libghostty-vt through
`go.mitchellh.com/libghostty`, the same engine as the server, so the snapshot loads natively and
rendering matches Rex.app.

```
cmd/trex/            main, flags: trex [attach] [-t SESSION] [-S SERVER], trex ls
internal/rexapi/     control connection: hello, requests, events, seq merge, reconnect token
internal/rexdata/    data connection: HELLO/RESUME, byte counting, APC rex1 message splitter
internal/pane/       one pane: libghostty Terminal fed by rexdata, snapshot decode, dirty cells
internal/layout/     view rects -> integer cell rects, border and separator geometry
internal/ui/         compositor: panes + borders + status line -> diffed output to the tty
internal/input/      tty input decoder -> Rex key events; prefix/sequence state; mouse
internal/actions/    tmux-named actions -> rexapi calls; default tmux binding layer
```

Libraries: `github.com/coder/websocket` (dials over the Unix socket via a custom
`http.Client`), `go.mitchellh.com/libghostty`, `golang.org/x/term` for raw mode. No Bubble Tea:
the screen is a cell compositor, not a widget tree.

### Phase 0: spike (decides the two open risks)

1. `rexapi` + `rexdata` minimal: attach to a session by label, open one pane's stream.
2. Feed snapshot + stream into a libghostty `Terminal`; print its rows. **Check**: the installed
   libghostty-vt 1.0.2 decodes the server's snapshot (version 1). If the Go binding or the
   system library cannot, fall back to discarding the snapshot up to the first nonce-marked APC
   and seeding the pane from `com.superlogical.terminal.format` with `format: "vt"` and all
   `extra_*` flags (already confirmed to exist).
3. Raw-mode single-pane attach: own the block, resize to the tty, forward keys, detach on
   `C-b d`. **Check**: typing latency and that `nvim`/`htop` render correctly.

### Phase 1: tmux-shaped attach

- Full session view: all windows, active window's tiled layer composited with borders, focused
  pane highlighted, zoom, live updates from `session_view_changed`/`active_window_changed`
  (re-fetch `session.view` when the event's revision is ahead).
- Status line: session label, window list with index and active marker, host, clock.
- Default layer (tmux names and keys): `C-b` then `%` `"` `c` `n` `p` `0-9` `o` arrows `z` `x`
  `&` `,` `$` `d` `s` `w` `{` `}` `!` `:`; resize with `C-b C-arrows` and a `resize` mode.
- Keymap wiring: send actions + default layer in `client.keymap`, use the merged result, re-fetch
  on `keymap_changed`; keys not bound go to the pane through `client.key`.
- Session and window chooser (`C-b s`, `C-b w`) from `session.list` and the view;
  `trex ls`, `trex -t NAME`, create-if-missing like `tmux new -A`.
- Mouse: click to focus, drag borders to resize, wheel to the pane or scrollback.

### Phase 2: the rest of the tmux feel

- Copy mode (`C-b [`): scrollback from the local emulator, vi keys, selection, OSC 52 copy out.
- Command prompt (`C-b :`) accepting tmux command names for the mapped actions.
- Floating layers drawn as popups; rename prompts; `client.undo_close`.
- Reconnect: control `reconnect_token`, data RESUME with exact byte counts; `-S` for remote hosts.
- Terminal events: bell, title, `clipboard_written`, `desktop_notification`, `child_exited`.

## Risks

- libghostty Go binding is v0 and cgo: builds need the C library (static link available).
- The snapshot byte format has no stability promise; the `format: "vt"` seed is the fallback.
- Translating tty input into `client.key` events is the fiddliest part; enabling the kitty
  keyboard protocol on the outer terminal when available keeps it lossless.
- Rex is pre-1.0 and proprietary; TRex pins `api_revision: 25` and the server translates.

## Verification

- Unit tests: APC splitter (nonce match, sequences split across messages), layout rect to cell
  rounding with no gaps or overlaps, seq/revision merge, key decoding tables.
- Integration test against a throwaway server: `rex server run --listen unix:///tmp/trex-test.sock
  --state-dir $(mktemp -d) --restore=false`, create a session, run `printf` commands, assert the
  pane's emulator text equals `rex capture`. Never against the user's live server.
- Manual, in a scratch session created with `rex new trex-scratch`: split, new window, zoom,
  resize, kill pane, detach and re-attach with screen intact; run `nvim`, `htop`, a 256-color
  test and wide characters; `rex keymap` lists TRex's actions; a `rex.bind` in `init.lua`
  overrides a default.

## Notes

- Nothing was changed on the system. The probe attached read-only to session `pane` and left;
  `/tmp/trex-probe/` holds the API document and a 2.2 KB stream sample.
- Lapp notes were not written because plan mode allows no writes; on approval, save this as a
  Lapp plan and log the session.
