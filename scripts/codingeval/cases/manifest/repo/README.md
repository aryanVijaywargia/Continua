# cargolist

`./dev export` writes `out/manifest.txt` from `data/ships.tsv`, for the terminal.
`./dev check` runs the tests.

## Changes

- The terminal reads manifests of format 2 only. `./dev export` writes it. `--plain` still writes
  format 1, for the old archive.
