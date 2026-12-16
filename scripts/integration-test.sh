#!/usr/bin/env bash
# Integration test: runs a throwaway Rex server, prints into a session, and
# checks that TRex's mirror of the pane (snapshot + stream through
# libghostty) shows the same text as `rex capture`. It never touches the
# user's own server.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TREX="$ROOT/bin/trex"
DIR="$(mktemp -d)"
SOCK="$DIR/server.sock"
export REX_SERVER="unix://$SOCK"
printf -- '-- trex integration test\n' >"$DIR/init.lua"

rex server run --listen "unix://$SOCK" --state-dir "$DIR/state" --restore=false \
  --config "$DIR/init.lua" >"$DIR/server.log" 2>&1 &
SERVER=$!
cleanup() {
  kill "$SERVER" 2>/dev/null || true
  wait "$SERVER" 2>/dev/null || true
  rm -rf "$DIR"
}
trap cleanup EXIT

for _ in $(seq 50); do [[ -S "$SOCK" ]] && break; sleep 0.1; done
[[ -S "$SOCK" ]] || { echo "server did not start"; cat "$DIR/server.log"; exit 1; }

rex new it-test >/dev/null
fail=0
check() {
  local name="$1"
  sleep 0.7
  local want got
  want="$(rex capture -s it-test --trim | sed -e 's/[[:space:]]*$//' -e '/^$/d' | tail -20)"
  got="$("$TREX" debug-capture -t it-test --wait 700ms | sed -e 's/[[:space:]]*$//' -e '/^$/d' | tail -20)"
  if [[ "$want" == "$got" ]]; then
    echo "ok   $name"
  else
    echo "FAIL $name"
    diff <(echo "$want") <(echo "$got") | head -20
    fail=1
  fi
}

check "initial snapshot"
rex send -s it-test $'printf "plain line\\n"\r'
check "plain output"
rex send -s it-test $'printf "\\033[1;31mred\\033[0m \\033[38;5;208morange\\033[0m \\033[48;2;10;20;30mrgb\\033[0m\\n"\r'
check "colored output"
rex send -s it-test $'printf "wide: \\xe6\\x97\\xa5\\xe6\\x9c\\xac \\xf0\\x9f\\x8e\\x89 end\\n"\r'
check "wide characters"
rex send -s it-test $'seq 1 200\r'
check "scrolling output"
rex send -s it-test $'printf "\\033[2J\\033[5;10Hmoved\\033[H"\r'
check "cursor movement"

# Reconnect: a TRex attached to it-test through tools/sockproxy, running in
# a pane of it-outer so `rex capture` shows its screen. kill -USR1 drops
# every connection the way a network drop does; while the proxy's socket is
# moved away, every retry fails and TRex shows its pill.
PROXY="$DIR/proxy.sock"
go build -C "$ROOT" -o "$DIR/sockproxy" ./tools/sockproxy
"$DIR/sockproxy" "$PROXY" "$SOCK" 2>"$DIR/proxy.log" &
PROXYPID=$!
trap 'kill "$PROXYPID" 2>/dev/null || true; cleanup' EXIT
for _ in $(seq 50); do [[ -S "$PROXY" ]] && break; sleep 0.1; done

outer() { rex capture -s it-outer 2>/dev/null; }
# wait_for NAME SECONDS CMD...: passes when CMD succeeds within SECONDS.
wait_for() {
  local name="$1" secs="$2"
  shift 2
  for _ in $(seq $((secs * 10))); do
    if "$@"; then echo "ok   $name"; return; fi
    sleep 0.1
  done
  echo "FAIL $name"
  outer | sed -e 's/[[:space:]]*$//' -e '/^$/d' | tail -15
  fail=1
}
shows() { outer | grep -qF -- "$1"; }
hides() { ! shows "$1"; }
windows() { [[ "$(rex window ls -s it-test -q | wc -l)" -eq "$1" ]]; }
drop() {
  mv "$PROXY" "$PROXY.off"
  kill -USR1 "$PROXYPID"
}
restore() { mv "$PROXY.off" "$PROXY"; }

rex send -s it-test $'clear; echo before-drop\r'
rex new it-outer --keep-open -- /bin/sh -c \
  "TREX_LOG='$DIR/trex.log' '$TREX' -S 'unix://$PROXY' -t it-test; echo trex-exit:\$?" >/dev/null
wait_for "reconnect: attached through the proxy" 10 shows before-drop

drop
wait_for "reconnect: pill while retrying" 10 shows "reconnecting… (attempt 2)"
wait_for "reconnect: last frame kept while retrying" 1 shows before-drop
restore
wait_for "reconnect: pill gone" 15 hides "reconnecting…"
rex send -s it-test $'echo after-drop\r'
wait_for "reconnect: data resumes" 15 shows after-drop
rex send -s it-outer $'\x02c'
wait_for "reconnect: control resumes (C-b c)" 10 windows 2

drop
wait_for "reconnect: pill on the second drop" 10 shows "reconnecting…"
rex send -s it-outer $'\x02d'
wait_for "reconnect: C-b d detaches while retrying" 5 shows "trex-exit:0"
restore

exit $fail
