#!/usr/bin/env bash
# Build instrumenta from this checkout and install it as ~/.local/bin/instrumenta.
#
#   ./install.sh            build, install, then offer to install missing system packages
#   ./install.sh --check    only report what is missing (Go, system packages, PATH)
#   ./install.sh --no-deps  build and install; do not offer apt-get
#
# Go is only needed to build. When no Go new enough is found, the official
# release is downloaded into ~/.cache/instrumenta/go (no sudo, checksum
# verified); it is safe to delete afterwards. Re-running is safe.
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
bindir="${INSTRUMENTA_BINDIR:-$HOME/.local/bin}"
cached_go="${XDG_CACHE_HOME:-$HOME/.cache}/instrumenta/go"
godir="${INSTRUMENTA_GODIR:-$cached_go}"
check=0
deps=1
for arg in "$@"; do
  case "$arg" in
    --check) check=1 ;;
    --no-deps) deps=0 ;;
    -h|--help) sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "install.sh: unknown option $arg" >&2; exit 2 ;;
  esac
done

say() { printf '%s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

case "$(uname -s)" in
  Linux) ;;
  *) die "instrumenta runs on Linux only (it reads lsblk and sysfs)" ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  armv7l|armv6l) arch=armv6l ;;
  *) die "unsupported CPU: $(uname -m)" ;;
esac

# The Go version go.mod asks for, e.g. 1.24.2.
need="$(sed -n 's/^go \([0-9.]*\).*/\1/p' "$repo/go.mod")"

# version_ge A B: is version A >= B (dotted numbers)?
version_ge() { [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n1)" = "$2" ]; }

go_version() { "$1" env GOVERSION 2>/dev/null | sed 's/^go//'; }

find_go() {
  local g v
  for g in "$(command -v go 2>/dev/null || true)" "$godir/bin/go" "$HOME/.local/go/bin/go" /usr/local/go/bin/go; do
    # ~/.local/go: where earlier versions of this script put it
    [ -n "$g" ] && [ -x "$g" ] || continue
    v="$(go_version "$g")"
    if [ -n "$v" ] && version_ge "$v" "$need"; then
      printf '%s\n' "$g"
      return 0
    fi
  done
  return 1
}

install_go() {
  if [ -e "$godir" ] && [ "$godir" != "$cached_go" ]; then
    die "$godir exists but holds no Go >= $need; move it away and re-run"
  fi
  command -v curl >/dev/null || die "curl is needed to download Go"
  local meta ver file sum
  say "Downloading Go (no Go >= $need found)…"
  meta="$(curl -fsSL 'https://go.dev/dl/?mode=json')" || die "cannot reach go.dev"
  ver="$(printf '%s' "$meta" | sed -n 's/.*"version": *"\(go[0-9.]*\)".*/\1/p' | head -n1)"
  [ -n "$ver" ] || die "cannot read the latest Go version from go.dev"
  file="$ver.linux-$arch.tar.gz"
  # The JSON lists each file's fields on their own lines, sha256 a few lines
  # after filename: take the first sha256 that follows this file's name.
  sum="$(printf '%s\n' "$meta" | awk -v f="\"$file\"" '
    index($0, f) { found = 1 }
    found && /"sha256"/ { gsub(/.*"sha256": *"|".*/, ""); print; exit }')"
  [ ${#sum} -eq 64 ] || die "no checksum for $file on go.dev"
  go_tmp="$(mktemp -d)"   # global: the EXIT trap runs after this function returns
  trap 'rm -rf "$go_tmp"' EXIT
  curl -fsSL -o "$go_tmp/$file" "https://go.dev/dl/$file" || die "download of $file failed"
  printf '%s  %s\n' "$sum" "$go_tmp/$file" | sha256sum -c --quiet - || die "checksum mismatch for $file; not installed"
  mkdir -p "$(dirname "$godir")"
  tar -C "$go_tmp" -xzf "$go_tmp/$file"
  # Only this script's own cache can still be there (checked above): too old.
  if [ -e "$godir" ]; then chmod -R u+w "$godir" && rm -rf "$godir"; fi
  mv "$go_tmp/go" "$godir"
  say "Installed $ver in $godir (checksum $sum verified)"
}

if [ "$check" = 1 ]; then
  status=0
  if g="$(find_go)"; then say "✓ Go $(go_version "$g") ($g)"; else say "✗ no Go >= $need (install.sh would download it to $godir)"; fi
  if [ -x "$bindir/instrumenta" ]; then
    say "✓ $("$bindir/instrumenta" --version) in $bindir"
    "$bindir/instrumenta" doctor --quiet || status=1
  else
    say "✗ instrumenta is not installed in $bindir"; status=1
  fi
  case ":$PATH:" in *":$bindir:"*) ;; *) say "✗ $bindir is not on PATH"; status=1 ;; esac
  exit "$status"
fi

# A link was put there by something else that manages instrumenta (a
# deployment tool, a package manager): replacing it would break its updates.
if [ -L "$bindir/instrumenta" ]; then
  die "$bindir/instrumenta is a link to $(readlink "$bindir/instrumenta"), so something else installs instrumenta here; update it there, or set INSTRUMENTA_BINDIR to install elsewhere"
fi

go_bin="$(find_go)" || { install_go; go_bin="$godir/bin/go"; }
say "Building with Go $(go_version "$go_bin")…"

tmp_bin="$(mktemp)"
GO="$go_bin" "$repo/scripts/build.sh" "$tmp_bin"
mkdir -p "$bindir"
# Replace atomically: a running instrumenta keeps its old file.
mv -f "$tmp_bin" "$bindir/instrumenta"
say "Installed $("$bindir/instrumenta" --version) → $bindir/instrumenta"

case ":$PATH:" in
  *":$bindir:"*) ;;
  *) say "Note: $bindir is not on PATH; add it to your shell's startup file." ;;
esac

# System programs the tools call (mkfs.exfat and friends).
if ! "$bindir/instrumenta" doctor --quiet; then
  if [ "$deps" = 1 ] && [ -t 0 ] && command -v apt-get >/dev/null; then
    pkgs="$("$bindir/instrumenta" doctor --quiet | sed -n 's/^ *sudo apt-get install -y //p')"
    printf 'Install them now with sudo apt-get (%s)? [y/N] ' "$pkgs"
    read -r answer
    case "$answer" in
      y|Y|yes) # shellcheck disable=SC2086
        sudo apt-get install -y $pkgs ;;
      *) say "Skipped. The tool asks again when an action needs them." ;;
    esac
  fi
fi
