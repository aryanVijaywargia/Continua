#!/bin/sh
# Installs the `continua` binary from a GitHub release of Continua (#464):
#
#   curl -fsSL https://raw.githubusercontent.com/aryanVijaywargia/Continua/main/install.sh | sh
#
# It picks the release archive for this OS (macOS or Linux) and CPU (amd64 or arm64),
# checks the archive against the release's checksum file, and copies `continua` into a
# directory of the user. It never uses sudo.
#
# Environment:
#   CONTINUA_VERSION       release to install, such as 0.2.0 or v0.2.0 (default: the latest release)
#   CONTINUA_INSTALL_DIR   directory for the binary (default: ~/.local/bin)
#   CONTINUA_RELEASES_URL  where the releases are (default: the GitHub releases of Continua);
#                          https, or http on 127.0.0.1 or localhost for scripts/install-smoke.sh
#
# Everything is in functions, so a download that stops halfway runs nothing.
set -eu

say() {
  echo "continua-install: $*"
}

die() {
  echo "continua-install: error: $*" >&2
  exit 1
}

need() {
  command -v "$1" > /dev/null 2>&1 || die "this script needs '$1'"
}

detect_os() {
  case $(uname -s) in
    Darwin) echo darwin ;;
    Linux) echo linux ;;
    MINGW* | MSYS* | CYGWIN* | Windows_NT)
      die "use the Windows .zip archive from https://github.com/aryanVijaywargia/Continua/releases" ;;
    *) die "no release build for the OS $(uname -s): build from source instead" ;;
  esac
}

detect_arch() {
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) die "no release build for the CPU $(uname -m): build from source instead" ;;
  esac
  # A shell under Rosetta reports x86_64 on an Apple silicon Mac: install the native build.
  if [ "$1" = darwin ] && [ "$arch" = amd64 ] &&
    [ "$(sysctl -n sysctl.proc_translated 2> /dev/null || true)" = 1 ]; then
    arch=arm64
  fi
  echo "$arch"
}

# curl with the options of every request. $proto is =https, or =http,https for a local server.
fetch() {
  curl -fsS --connect-timeout 15 --retry 3 --proto "$proto" --proto-redir '=https' "$@"
}

# Prints the version of the latest release. GitHub redirects <releases>/latest to
# <releases>/tag/v<version>, or to <releases> when there is no release yet.
latest_version() {
  headers=$(fetch -I "$1/latest") || die "could not reach $1/latest"
  location=$(printf '%s\n' "$headers" | awk 'tolower($1) == "location:" { print $2 }' | tr -d '\r')
  case $location in
    */releases/tag/v*) echo "${location##*/tag/v}" ;;
    *) die "found no release at $1 (set CONTINUA_VERSION to pick one)" ;;
  esac
}

download() {
  fetch -L -o "$2" "$1" || die "could not download $1"
}

sha256() {
  if command -v sha256sum > /dev/null 2>&1; then
    sha256sum "$1" | cut -d ' ' -f 1
  elif command -v shasum > /dev/null 2>&1; then
    shasum -a 256 "$1" | cut -d ' ' -f 1
  else
    die "this script needs 'sha256sum' or 'shasum' to check the download"
  fi
}

main() {
  need curl
  need tar
  need awk

  os=$(detect_os)
  arch=$(detect_arch "$os")
  releases=${CONTINUA_RELEASES_URL:-https://github.com/aryanVijaywargia/Continua/releases}
  releases=${releases%/}
  proto='=https'
  if [ -n "${CONTINUA_RELEASES_URL:-}" ]; then
    say "using the releases at $releases"
    case $releases in
      https://*) ;;
      *@*) die "CONTINUA_RELEASES_URL must use https, or http on 127.0.0.1 or localhost" ;;
      http://127.0.0.1:* | http://127.0.0.1/* | http://localhost:* | http://localhost/*) proto='=http,https' ;;
      *) die "CONTINUA_RELEASES_URL must use https, or http on 127.0.0.1 or localhost" ;;
    esac
  fi
  version=${CONTINUA_VERSION:-}
  if [ -z "$version" ]; then
    version=$(latest_version "$releases")
  fi
  version=${version#v}
  if [ -n "${CONTINUA_INSTALL_DIR:-}" ]; then
    dir=$CONTINUA_INSTALL_DIR
  elif [ -n "${HOME:-}" ]; then
    dir=$HOME/.local/bin
  else
    die "HOME is not set: set CONTINUA_INSTALL_DIR to the directory for the binary"
  fi

  archive=continua_${version}_${os}_${arch}.tar.gz
  checksums=continua_${version}_checksums.txt
  base=$releases/download/v$version

  tmp=$(mktemp -d)
  staged=
  trap 'rm -rf "$tmp"; [ -z "$staged" ] || rm -f "$staged"' EXIT
  trap 'exit 1' HUP INT TERM

  say "downloading continua $version for $os/$arch"
  download "$base/$archive" "$tmp/$archive"
  download "$base/$checksums" "$tmp/$checksums"

  want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/$checksums")
  [ -n "$want" ] || die "$checksums has no checksum for $archive"
  got=$(sha256 "$tmp/$archive")
  if [ "$want" != "$got" ]; then
    die "checksum mismatch for $archive: $checksums says $want, the download is $got. Nothing was installed."
  fi

  tar -xzf "$tmp/$archive" -C "$tmp" continua
  mkdir -p "$dir" || die "could not create $dir: set CONTINUA_INSTALL_DIR to a directory you can write"
  # Copy next to the target, check that it runs, then rename: a running continua keeps
  # its old file, and a binary that does not run replaces nothing.
  staged=$dir/.continua.$$
  cp "$tmp/continua" "$staged" || die "could not write to $dir: set CONTINUA_INSTALL_DIR to a directory you can write"
  chmod 755 "$staged"
  installed=$("$staged" version) || die "the downloaded continua does not run on this machine. Nothing was installed."
  mv -f "$staged" "$dir/continua"
  say "installed $dir/continua: $installed"
  case ":${PATH:-}:" in
    *":$dir:"*) say "run: continua" ;;
    *)
      say "$dir is not on your PATH. Add it, for example in ~/.profile:"
      say "  export PATH=\"$dir:\$PATH\""
      say "or run: $dir/continua"
      ;;
  esac
}

main "$@"
