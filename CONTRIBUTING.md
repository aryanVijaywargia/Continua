# Contributing to Continua

## Project orientation

Before making changes, skim:

- [`docs-site/concepts/overview.mdx`](./docs-site/concepts/overview.mdx): current architecture and runtime components
- [`docs-site/concepts/data-model.mdx`](./docs-site/concepts/data-model.mdx): persisted entity model and identity rules
- [`AGENTS.md`](./AGENTS.md): repo conventions, generated-file boundaries, testing expectations

## Development workflow

1. Run `make generate` after changing OpenAPI, sqlc queries, or migrations
2. Run `make lint` before committing
3. Run `make test` before pushing. It needs no database
4. For docs changes: `make docs-dev` to preview locally (requires `npm i -g mint`)

## Release builds

GoReleaser (`.goreleaser.yaml`) builds `continua` for macOS, Linux and Windows on amd64 and
arm64: 6 archives and a checksum file. Each binary embeds the web UI.

- `make release-snapshot` builds them into `dist/` and publishes nothing. It installs the
  pinned GoReleaser into `bin/`, which fetches the newer Go toolchain that GoReleaser needs.
- `scripts/tag-release.sh <version>` makes the tag of a release, and pushes nothing. `go install`
  compiles the files of the tagged commit, and git has no built web UI on main. So the tag is on
  a commit that adds the built UI on top of a commit of main. This commit is on no branch.
- `scripts/go-install-smoke.sh <tag>` runs `go install` for such a tag in this checkout, with an
  empty module cache, and checks the version and the UI of the binary. To try it without a
  release: `scripts/tag-release.sh --test 0.0.0-test HEAD`, then `git tag -d v0.0.0-test`.
- `scripts/release-smoke.sh dist <os>_<arch>` starts one binary and checks `GET /api/health`
  and the UI. `scripts/docker-smoke.sh dist` builds the Docker image and checks that it
  keeps its data in a named volume. It needs a running Docker daemon.
- `scripts/install-smoke.sh dist script` runs `install.sh` against the archives on a local
  server. Its `brew` mode installs the Homebrew cask and changes the machine's Homebrew, so
  run it only in CI. Its `quickstart` mode follows the [quickstart](./docs-site/guides/quickstart.mdx)
  in an empty home directory, from `install.sh` to the first trace, and fails after 60 s. It
  needs port 8080, and it downloads the SDK's dependencies from PyPI.
- `python3 sdks/python/scripts/build_wheels.py dist dist/wheels` puts the binaries of the
  archives into Python wheels, and `python3 sdks/python/scripts/wheel_smoke.py dist/wheels`
  installs them into temporary environments and runs them. See [Python package](#python-package).
- `.github/workflows/release.yml` runs the snapshot build and these checks on each push to
  main, and on a pull request that changes the packaging files in its `paths` list. For
  another pull request, start it by hand when you need it. A pushed `v*` tag also publishes the
  archives as a GitHub release, after the checks pass, opens a pull request that updates the
  Homebrew cask `Casks/continua.rb`, and uploads the Python packages to PyPI. Merge that pull
  request to release the cask.
- GitHub often has no free Mac with an Apple chip, and cancels a job that waited 15 minutes for
  one. The workflow then tries again by itself, three times in all. When the job `macOS` fails
  because all tries were cancelled, use "Re-run failed jobs".

**Repository setup.** The owner did these two steps before `v0.2.0`. Check them again when the
repository, the workflow or the PyPI project changes:

1. Turn on Settings > Actions > General > "Allow GitHub Actions to create and approve pull
   requests". The rulesets on main take changes only through a pull request, and without this
   setting GitHub Actions cannot open one: the tag still publishes the GitHub release and
   pushes the cask branch, but then the `publish` job fails and nothing goes to PyPI.
2. On PyPI, add a trusted publisher to the project `continua-sdk`: owner `aryanVijaywargia`,
   repository `Continua`, workflow `release.yml`, environment `pypi`. Remove the old publisher for
   `python-sdk-release.yml`, which published 0.1.0. That workflow is gone from main, but a
   `python-sdk-v*` tag on an older commit or on `hosted` still runs it, and it would publish a
   package without the binary.

### Python package

`build_wheels.py` compiles nothing. It makes 8 files: one wheel for each archive, with the SDK
and the `continua` binary, and the pure-Python wheel and the sdist, for every other platform.
Those two give only the SDK and install no `continua` command: users get the binary with
Homebrew, with `install.sh`, or from the releases page. The script stops when one of the 6
archives is missing, or when the archives of a release do not have the version of the package.

**One version.** The binary and the Python package of a release have the same version.
GoReleaser takes it from the tag, and the package from `sdks/python/pyproject.toml`. The
release workflow stops before it publishes anything when the two differ. For each release:

1. Merge a pull request that sets the new version: run `uv version <version>` in `sdks/python`
   (it changes `pyproject.toml` and `uv.lock`), and set `__version__` in
   `src/continua/__init__.py` and the changelogs. The version for a tag such as `v0.3.0-rc.1`
   is `0.3.0rc1`.
2. Check that the CI workflow passed on that commit of main. The release does not wait for it,
   and it does not run the Go, web and Python test suites. A later push to main can cancel the
   CI run: start it again.
3. Run `scripts/tag-release.sh <version> <commit>` with that commit, and push the tag with the
   command that it prints. Never move a tag after the push: the Go module proxy keeps the first
   files that it sees for a version, so a correction needs a new version.

**PyPI.** The package is `continua-sdk`: `pip install continua-sdk` gives `import continua` and
the `continua` command. The PyPI project `continua` belongs to another author.

After the `publish` job, `release-wheels` downloads the archives of the GitHub release, checks
them against the checksum file, and builds the 8 files. Then `pypi` uploads them with trusted
publishing. Only a `v*` tag pushed to this repository runs these two jobs.

- A pre-release tag such as `v0.3.0-rc.1` also uploads to PyPI. `pip install continua-sdk`
  keeps the latest final version, and `pip install --pre continua-sdk` takes the pre-release.
- When `release-wheels` or `pypi` fails, open that job and use its own "Re-run" button, within
  14 days: PyPI takes no new files for an older release. PyPI ignores the files that it already
  has and takes the rest. "Re-run all jobs" does not work, and "Re-run failed jobs" does not
  when a macOS try was cancelled: both start `publish` again, which fails, because the GitHub
  release already has its archives.
- When `publish` fails after it made the GitHub release, for example because it could not open
  the cask pull request, PyPI has no files yet. Correct the cause, delete the GitHub release but
  keep the tag, and use "Re-run failed jobs".
- PyPI never takes other contents for a file name that it has. To fix a published package,
  release a new version.

## PR checklist

- [ ] `make generate` produces no diff
- [ ] `make lint` passes
- [ ] `make test` passes
- [ ] Documentation updated if needed (`docs-site/`)
- [ ] Never edit generated files directly (see [`AGENTS.md`](./AGENTS.md#contracts-generation-and-generated-files))
