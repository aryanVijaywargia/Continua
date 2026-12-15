package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

// portUnavailable reports whether a listen failed because another socket holds the port,
// or because Windows reserves it: Hyper-V, WSL and Docker exclude port ranges, and a
// listen in one fails with WSAEACCES.
func portUnavailable(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE) || errors.Is(err, windows.WSAEACCES)
}
