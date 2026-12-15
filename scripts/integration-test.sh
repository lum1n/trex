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

exit $fail
