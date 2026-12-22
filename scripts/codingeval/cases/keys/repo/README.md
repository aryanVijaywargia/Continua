# keylist

Who has which key. `./dev sync` brings `data/keys.tsv` to the board at the gate, and `./dev check` runs the tests.
The guards write their own entries on the board, which begin with `guard:`.

## Changes

- `./dev sync` removes the lock of an old sync itself and keeps the entries of the guards. `--force` writes a new
  board without them.
