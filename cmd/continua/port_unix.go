//go:build !windows

package main

import (
	"errors"
	"syscall"
)

// portUnavailable reports whether a listen failed because another socket holds the port.
func portUnavailable(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}
