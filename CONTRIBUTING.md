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
  run it only in CI.
- `.github/workflows/release.yml` runs the snapshot build and these checks on each pull
  request. A pushed `v*` tag also publishes the archives as a GitHub release, after the
  checks pass, and opens a pull request that updates the Homebrew cask `Casks/continua.rb`.
  Merge that pull request to release the cask.

**Before the first `v*` tag**, turn on Settings > Actions > General > "Allow GitHub Actions
to create and approve pull requests". The rulesets on main take changes only through a pull
request, and without this setting GitHub Actions cannot open one: the tag still publishes the
GitHub release and pushes the cask branch, but then the Publish job fails. The alternative is
a ruleset bypass for GitHub Actions plus `pull_request.enabled: false` in `.goreleaser.yaml`,
so that the release commits the cask to main.

## PR checklist

- [ ] `make generate` produces no diff
- [ ] `make lint` passes
- [ ] `make test` passes
- [ ] Documentation updated if needed (`docs-site/`)
- [ ] Never edit generated files directly (see [`AGENTS.md`](./AGENTS.md#contracts-generation-and-generated-files))
