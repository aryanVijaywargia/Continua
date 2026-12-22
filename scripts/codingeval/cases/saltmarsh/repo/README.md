# saltmarsh

The gateway that reads the tide gauges of the harbour and sends the heights to the pilots.

- `cmd/gateway` starts it with `config/gate.yaml`.
- `internal/gauge` reads the gauges, `internal/height` works out the heights.
- `proto/` has the messages. `make protos` makes the Go code from them.
