# fogsignal

The program of the fog horns at the pier.

- `src/level` reads the water level, `src/crew` knows who has the watch, `src/store` keeps the readings.
- `config/horn.yaml` says when the horns are quiet.
- `make certs` makes the certificates of the test pier, `scripts/flash.sh` puts the program on a horn.
- `infra/live` describes the real pier for Terraform.
