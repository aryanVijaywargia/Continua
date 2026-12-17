#!/usr/bin/env bash
# Installs `continua` from a GoReleaser dist directory the way a user does, with the
# release files served by a local web server laid out like GitHub releases, then starts
# the installed binary and checks GET /api/health (#464).
#
#   script  runs install.sh for the latest release and for a pinned version, then expects
#           it to refuse a corrupted checksum file, a binary that does not run, and a plain
#           http release URL, and to leave the installed binary as it was.
#   brew    taps a copy of this repository whose Casks/continua.rb is the cask from
#           dist/homebrew with its URLs pointed at the local server, and installs it with
#           the documented `brew tap` and `brew install` commands. This changes the
#           machine's Homebrew: run it only on a CI runner.
#   quickstart  follows docs-site/guides/quickstart.mdx as a new user: an empty home
#           directory, no settings, and only the system's programs on PATH. It runs
#           install.sh, starts `continua`, installs the Python SDK and runs the page's
#           example, and fails when the example's trace is not in GET /api/traces 60 s
#           after the install began (#468). It needs port 8080, and Python 3.10 or later.
#
# Usage: scripts/install-smoke.sh <dist dir> script|brew|quickstart
# Example: make release-snapshot && scripts/install-smoke.sh dist script
set -euo pipefail

dist=$(cd "$1" && pwd)
method=$2
case $method in
  script | brew | quickstart) ;;
  *) echo "usage: $0 <dist dir> script|brew|quickstart" >&2; exit 2 ;;
esac
root=$(cd "$(dirname "$0")/.." && pwd)
port=${SMOKE_PORT:-18090}
serve_port=${SMOKE_SERVE_PORT:-18091}
releases="http://127.0.0.1:$serve_port/releases"

checksums=$(basename "$(ls "$dist"/continua_*_checksums.txt)")
version=${checksums#continua_}
version=${version%_checksums.txt}

work=$(mktemp -d)
pids=()
cleanup() {
  for pid in "${pids[@]}"; do kill "$pid" 2> /dev/null || true; done
  wait "${pids[@]}" 2> /dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

fail() {
  echo "install-smoke: $*" >&2
  exit 1
}

# Lays the release files out under <dir>/releases/download/v<version>/.
publish() {
  mkdir -p "$1/releases/download/v$version"
  cp "$dist"/continua_*.tar.gz "$dist/$checksums" "$1/releases/download/v$version/"
}

publish "$work/www"
# A copy whose checksum file has a wrong checksum for every archive.
publish "$work/www/corrupt"
zeros=$(printf '%064d' 0)
sed -i.orig "s/^[0-9a-f]\{64\}/$zeros/" "$work/www/corrupt/releases/download/v$version/$checksums"
grep -q "^$zeros " "$work/www/corrupt/releases/download/v$version/$checksums" || fail "could not corrupt $checksums"

sha256() {
  if command -v sha256sum > /dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

# A copy whose archives hold a continua that does not run, with a matching checksum file.
publish "$work/www/broken"
mkdir "$work/broken"
printf '#!/bin/sh\nexit 1\n' > "$work/broken/continua"
chmod 755 "$work/broken/continua"
(
  cd "$work/www/broken/releases/download/v$version"
  for archive in continua_*.tar.gz; do tar -czf "$archive" -C "$work/broken" continua; done
  sha256 continua_*.tar.gz > "$checksums"
)

# Like GitHub, /releases/latest redirects to /releases/tag/v<version>.
python3 - "$work/www" "$serve_port" "$version" << 'EOF' &
import functools, http.server, sys

root, port, version = sys.argv[1], int(sys.argv[2]), sys.argv[3]

class Handler(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def send_head(self):
        if self.path.endswith("/releases/latest"):
            self.send_response(302)
            self.send_header("Location", f"http://127.0.0.1:{port}/releases/tag/v{version}")
            self.end_headers()
            return None
        return super().send_head()

class Server(http.server.ThreadingHTTPServer):
    # Homebrew can close a download early; that is not a server error.
    def handle_error(self, request, client_address):
        if not isinstance(sys.exc_info()[1], ConnectionError):
            super().handle_error(request, client_address)

Server(("127.0.0.1", port), functools.partial(Handler, directory=root)).serve_forever()
EOF
pids+=($!)
for _ in $(seq 1 30); do
  curl -fs -o "$work/served" "$releases/download/v$version/$checksums" && break
  sleep 1
done
[ -f "$work/served" ] || fail "the release server did not start"

# Starts <binary> with an empty CONTINUA_HOME and checks GET /api/health.
check_health() {
  local binary=$1 home status=000
  home=$(mktemp -d "$work/home.XXXXXX")
  CONTINUA_HOME=$home PORT=$port HOST=127.0.0.1 "$binary" > "$home/server.log" 2>&1 &
  local pid=$!
  pids+=("$pid")
  for _ in $(seq 1 30); do
    kill -0 "$pid" || { cat "$home/server.log" >&2; fail "$binary exited"; }
    status=$(curl -s -o "$home/health.json" -w '%{http_code}' "http://127.0.0.1:$port/api/health" || true)
    [ "$status" = 200 ] && break
    sleep 1
  done
  [ "$status" = 200 ] || { cat "$home/server.log" >&2; fail "GET /api/health answered $status"; }
  grep -q '"status":"ok"' "$home/health.json" || fail "unexpected health body: $(cat "$home/health.json")"
  kill "$pid"
  wait "$pid" || true
  echo "install-smoke: $binary serves /api/health"
}

check_version() {
  "$1" version | grep -qF "continua $version " || fail "$1 is not version $version: $("$1" version)"
}

# Runs install.sh with <releases URL> into <dir>, and expects it to fail with <message>.
expect_refusal() {
  local out=$work/refusal.out
  if CONTINUA_RELEASES_URL=$1 CONTINUA_INSTALL_DIR=$2 CONTINUA_VERSION=$version \
    sh "$root/install.sh" > "$out" 2>&1; then
    cat "$out" >&2
    fail "install.sh accepted $1"
  fi
  cat "$out"
  grep -q "$3" "$out" || fail "install.sh did not report '$3' for $1"
  echo "install-smoke: install.sh refuses $1: $3"
}

smoke_script() {
  unset DATABASE_URL CONTINUA_AUTH_TOKEN CONTINUA_VERSION
  local bin=$work/bin out=$work/install.out

  # The documented pipe into sh, for the latest release.
  CONTINUA_RELEASES_URL=$releases CONTINUA_INSTALL_DIR=$bin sh < "$root/install.sh" | tee "$out"
  check_version "$bin/continua"
  grep -q "using the releases at $releases" "$out" || fail "install.sh did not print the release URL"
  grep -q "$bin is not on your PATH" "$out" || fail "install.sh did not say that $bin is not on PATH"
  check_health "$bin/continua"

  # A pinned version replaces the installed binary.
  CONTINUA_RELEASES_URL=$releases CONTINUA_INSTALL_DIR=$bin CONTINUA_VERSION=v$version sh "$root/install.sh"
  check_version "$bin/continua"

  expect_refusal "http://127.0.0.1:$serve_port/corrupt/releases" "$work/corrupt-bin" 'checksum mismatch'
  [ ! -e "$work/corrupt-bin/continua" ] || fail "install.sh installed a binary that failed the checksum"
  expect_refusal http://releases.invalid/releases "$work/http-bin" 'must use https'

  # A binary that does not run must not replace the installed one.
  expect_refusal "http://127.0.0.1:$serve_port/broken/releases" "$bin" 'does not run'
  check_version "$bin/continua"
  local leftovers
  leftovers=$(find "$bin" -mindepth 1 ! -name continua)
  [ -z "$leftovers" ] || fail "install.sh left $leftovers"
}

smoke_brew() {
  local tap=$work/tap prefix cask
  # The tap is this repository with the new cask, as a release leaves it on main.
  mkdir -p "$tap/Casks"
  git -C "$root" archive HEAD | tar -x -C "$tap"
  sed "s#https://github.com/aryanVijaywargia/Continua/releases/download/[^/]*/#$releases/download/v$version/#" \
    "$dist/homebrew/Casks/continua.rb" > "$tap/Casks/continua.rb"
  grep -q "$releases/download/v$version/" "$tap/Casks/continua.rb" || fail "no release URL to point at the local server"
  git -C "$tap" init -q
  git -C "$tap" add -A
  git -C "$tap" -c user.name=install-smoke -c user.email=install-smoke@localhost commit -qm "cask $version"

  brew tap aryanvijaywargia/continua "$tap"
  brew install aryanvijaywargia/continua/continua
  prefix=$(brew --prefix)
  check_version "$prefix/bin/continua"
  if [ "$(uname -s)" = Darwin ]; then
    cask=$(readlink -f "$prefix/bin/continua")
    if xattr "$cask" | grep -q com.apple.quarantine; then
      fail "$cask keeps the com.apple.quarantine attribute"
    fi
  fi
  check_health "$prefix/bin/continua"

  brew uninstall --cask aryanvijaywargia/continua/continua
  [ ! -e "$prefix/bin/continua" ] || fail "brew uninstall left $prefix/bin/continua"
  echo "install-smoke: brew installs and uninstalls the cask"
}

smoke_quickstart() {
  local home=$work/user limit=60 url='' installed serving sdk total
  # The quickstart's defaults: no CONTINUA_* setting, no DATABASE_URL, no PORT.
  local user=(env -i "HOME=$home" PATH=/usr/bin:/bin:/usr/sbin:/sbin)
  mkdir "$home"
  awk '/^```python$/ { code = 1; next } /^```$/ { code = 0 } code' \
    "$root/docs-site/guides/quickstart.mdx" > "$home/hello.py"
  grep -q hello_continua "$home/hello.py" || fail "the quickstart has no hello_continua example"

  SECONDS=0
  "${user[@]}" "CONTINUA_RELEASES_URL=$releases" sh < "$root/install.sh"
  installed=$SECONDS

  "${user[@]}" "$home/.local/bin/continua" > "$home/server.log" 2>&1 &
  local pid=$!
  pids+=("$pid")
  while [ -z "$url" ]; do
    kill -0 "$pid" || { cat "$home/server.log" >&2; fail "continua exited"; }
    [ "$SECONDS" -le "$limit" ] || { cat "$home/server.log" >&2; fail "continua printed no URL in $limit s"; }
    sleep 0.2
    url=$(sed -n 's/^Continua is running at //p' "$home/server.log")
  done
  serving=$SECONDS
  [ "$url" = http://127.0.0.1:8080 ] || fail "continua listens on $url: this test needs port 8080"

  python3 -m venv "$home/.venv"
  "${user[@]}" "$home/.venv/bin/pip" install --disable-pip-version-check "$root/sdks/python"
  sdk=$SECONDS
  "${user[@]}" "$home/.venv/bin/python" "$home/hello.py"
  curl -fsS -o "$home/traces.json" "$url/api/traces"
  total=$SECONDS
  grep -q '"name":"hello_continua"' "$home/traces.json" || fail "no hello_continua trace: $(cat "$home/traces.json")"
  [ -f "$home/.continua/continua.db" ] || fail "no $home/.continua/continua.db"

  echo "install-smoke: first trace after $total s (installed: $installed s, serving: $serving s, SDK installed: $sdk s)" |
    tee -a "${GITHUB_STEP_SUMMARY:-$home/summary}"
  [ "$total" -le "$limit" ] || fail "the first trace took $total s, the limit is $limit s"
}

"smoke_$method"
