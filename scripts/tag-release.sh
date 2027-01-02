#!/usr/bin/env bash
# Makes the tag v<version> for a release, and pushes nothing.
#
# `go install` compiles the files of the tagged commit, and the built web UI is not in git.
# So the tag is not on the commit of main itself. It is on one commit on top of it, which
# only adds the built UI in internal/web/static and is on no branch.
# .github/workflows/release.yml refuses any other tag.
#
# Usage: scripts/tag-release.sh [--test] <version> [commit]
#   <version>  such as 0.3.0 or 0.3.0-rc.1: the version in sdks/python/pyproject.toml
#   [commit]   a commit on main, by default the newest one on GitHub
#   --test     makes the tag for any commit and version, to try `go install` before a release
set -euo pipefail

test=false
if [ "${1:-}" = --test ]; then
  test=true
  shift
fi
version=${1:?usage: scripts/tag-release.sh [--test] <version> [commit]}
version=${version#v}
tag="v$version"

die() {
  echo "tag-release: $*" >&2
  exit 1
}

cd "$(dirname "$0")/.."
if [ "$test" = false ]; then
  git fetch --quiet origin +refs/heads/main:refs/remotes/origin/main
  [ -z "$(git ls-remote origin "refs/tags/$tag")" ] || die "$tag is on GitHub already"
fi
commit=$(git rev-parse --verify "${2:-origin/main}^{commit}")
! git rev-parse --quiet --verify "refs/tags/$tag" > /dev/null || die "the tag $tag exists here already"
if [ "$test" = false ]; then
  git merge-base --is-ancestor "$commit" origin/main || die "$commit is not on main"
fi

# A new checkout: an ignored file of this one, such as web/.env.local, changes the built UI.
work=$(mktemp -d)
tagged=false
good=false
cleanup() {
  git worktree remove --force "$work/tree" || true
  rm -rf "$work"
  if [ "$tagged" = true ] && [ "$good" = false ]; then
    git tag -d "$tag"
  fi
}
trap cleanup EXIT
git worktree add --quiet --detach "$work/tree" "$commit"

if [ "$test" = false ]; then
  package=$(cd "$work/tree/sdks/python" && uv version --short)
  want=$(cd "$work/tree/sdks/python" && uv version --short --frozen --dry-run "$version")
  [ "$want" = "$package" ] || die "sdks/python/pyproject.toml has the version $package, not $want"
fi

(
  cd "$work/tree"
  pnpm install --frozen-lockfile
  make build-web
  git add --force internal/web/static
  # Empty when <commit> is a release tag itself, which has the built UI.
  git commit --quiet --no-verify --allow-empty -m "Release $tag: add the built web UI" \
    -m "Made by scripts/tag-release.sh from $commit, for go install."
  git rev-parse HEAD > "$work/commit"
)
tagged=true
git tag --no-sign -m "Continua $version" "$tag" "$(cat "$work/commit")"

scripts/go-install-smoke.sh "$tag"
good=true

echo
echo "Made $tag from $commit. To release it:"
echo "  git push origin $tag"
