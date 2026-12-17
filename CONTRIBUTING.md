# Contributing to Continua

## Project orientation

Before making changes, skim:

- [`docs-site/concepts/overview.mdx`](./docs-site/concepts/overview.mdx): current architecture and runtime components
- [`docs-site/concepts/data-model.mdx`](./docs-site/concepts/data-model.mdx): persisted entity model and identity rules
- [`AGENTS.md`](./AGENTS.md): repo conventions, generated-file boundaries, testing expectations

## Development workflow

1. Run `make generate` after changing OpenAPI, sqlc queries, or migrations
2. Run `make lint` before committing
3. Run `make test` before pushing. It needs no database: the store, ingest and API suites run on SQLite, and the tests that need Postgres skip. When you change Postgres code or migrations, also run `make test-go-postgres`, which runs the Go tests on the Postgres database at `TEST_DATABASE_URL` (default `postgres://continua:continua@localhost:5432/continua_test?sslmode=disable`)
4. For docs changes: `make docs-dev` to preview locally (requires `npm i -g mint`)

## Release builds

GoReleaser (`.goreleaser.yaml`) builds `continua` for macOS, Linux and Windows on amd64 and
arm64: 6 archives and a checksum file. Each binary embeds the web UI.

- `make release-snapshot` builds them into `dist/` and publishes nothing. It installs the
  pinned GoReleaser into `bin/`, which fetches the newer Go toolchain that GoReleaser needs.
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
- `.github/workflows/release.yml` runs the snapshot build and these checks on each pull
  request. A pushed `v*` tag also publishes the archives as a GitHub release, after the
  checks pass, and opens a pull request that updates the Homebrew cask `Casks/continua.rb`.
  Merge that pull request to release the cask.

**Before the first `v*` tag**, turn on Settings > Actions > General > "Allow GitHub Actions
to create and approve pull requests". The rulesets on main take changes only through a pull
request, and without this setting GitHub Actions cannot open one: the tag still publishes the
GitHub release and pushes the cask branch, but then the Publish job fails.

**After the first release**, remove the notes that say there is no release yet: run
`git grep -n 'first release'` and check the README, `docs-site/` and `sdks/python/README.md`.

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
2. Push the tag `v<version>` on that commit of main.

**PyPI.** The release workflow builds and tests the wheels, but does not publish them. These
steps are for the repository owner. They need the Actions pull-request setting above: without
it the `publish` job fails, and GitHub then skips every job that needs `publish`.

1. Choose the PyPI name. The package is `continua-sdk`, which this repository published as
   0.1.0. The PyPI project `continua` belongs to another author, so `pip install continua`
   does not install this package. For another name, change `name` in `pyproject.toml` and
   `PACKAGE` in `wheel_smoke.py`.
2. On PyPI, add a trusted publisher to the project, for the workflow `release.yml` and the
   environment `pypi` of this repository.
3. Add two jobs to `release.yml`. The first needs `publish` and has no `id-token` permission.
   It downloads the archives of the release, checks them against the checksum file, runs
   `build_wheels.py`, and uploads the 8 files as an artifact. The second needs the first, has
   only `id-token: write` and the environment `pypi`, and runs `uv publish` on that artifact.
   So no build code runs in the job that can publish. Do not publish the `snapshot-wheels`
   artifact: its wheels have the version of the release, but a snapshot binary.
4. Delete `.github/workflows/python-sdk-release.yml` in the same pull request. A `python-sdk-v*`
   tag publishes only the pure-Python package, without a check that a binary of that version
   exists.

## PR checklist

- [ ] `make generate` produces no diff
- [ ] `make lint` passes
- [ ] `make test` passes
- [ ] Documentation updated if needed (`docs-site/`)
- [ ] Never edit generated files directly (see [`AGENTS.md`](./AGENTS.md#contracts-generation-and-generated-files))
