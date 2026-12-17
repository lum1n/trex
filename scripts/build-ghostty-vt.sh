#!/usr/bin/env bash
# Builds Ghostty's libghostty-vt at the commit in ghostty-vt.ref (the commit
# go.mitchellh.com/libghostty pins) into .build-ghostty-vt/out, and writes the
# pkg-config files cgo needs. Source with `eval "$(scripts/build-ghostty-vt.sh --env)"`
# or use `make`, which sets PKG_CONFIG_PATH for you.
#
#   ZIG           zig >= 0.17 (default: zig on PATH)
#   GHOSTTY_SRC   ghostty checkout to build from (default: a clone in
#                 .build-ghostty-vt/src, checked out at the pinned ref)
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
REF="$(tr -d '[:space:]' <"$ROOT/ghostty-vt.ref")"
WORK="$ROOT/.build-ghostty-vt"
OUT="$WORK/out"
ZIG="${ZIG:-zig}"

if [[ "${1:-}" == "--env" ]]; then
  echo "export PKG_CONFIG_PATH=\"$OUT/lib/pkgconfig\${PKG_CONFIG_PATH:+:\$PKG_CONFIG_PATH}\""
  exit 0
fi

# cgo runs pkg-config to find the library, so check for it even when the
# library is already built.
command -v pkg-config >/dev/null || {
  echo "pkg-config not found. Install it with \`make deps\`, or: brew install pkgconf (macOS), or your distro's pkgconf package" >&2
  exit 1
}

if [[ -f "$OUT/.ref" && "$(cat "$OUT/.ref")" == "$REF" ]]; then
  echo "libghostty-vt already built at $REF"
  exit 0
fi

command -v "$ZIG" >/dev/null || { echo "zig not found (set ZIG)" >&2; exit 1; }

SRC="${GHOSTTY_SRC:-$WORK/src}"
if [[ -z "${GHOSTTY_SRC:-}" ]]; then
  if [[ ! -d "$SRC/.git" ]]; then
    mkdir -p "$WORK"
    git clone --filter=blob:none https://github.com/ghostty-org/ghostty.git "$SRC"
  fi
  git -C "$SRC" cat-file -e "$REF^{commit}" 2>/dev/null || git -C "$SRC" fetch --quiet origin
  git -C "$SRC" checkout --quiet --detach "$REF"
fi

cd "$SRC"
rm -rf zig-out
"$ZIG" build -Demit-lib-vt -Demit-xcframework=false -Doptimize=ReleaseFast
rm -rf "$OUT"
mkdir -p "$OUT/lib/pkgconfig"
cp -R zig-out/include "$OUT/include"
cp zig-out/lib/libghostty-vt.a "$OUT/lib/"
for name in libghostty-vt-static libghostty-vt; do
  cat >"$OUT/lib/pkgconfig/$name.pc" <<PC
prefix=$OUT
includedir=\${prefix}/include
libdir=\${prefix}/lib

Name: $name
Description: Ghostty VT library (static, built by trex)
Version: $REF
Cflags: -I\${includedir}
Libs: \${libdir}/libghostty-vt.a
PC
done
echo "$REF" >"$OUT/.ref"
echo "Built $OUT at $REF"
