package config

import "go.uber.org/fx"

// Module provides the configuration of the server.
var Module = fx.Provide(LoadServer)
