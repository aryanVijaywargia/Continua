//go:build !unix

package main

import "os/exec"

// stopWithChildren does nothing here: claude plugin eval has no sandbox on Windows, so no run starts.
func stopWithChildren(*exec.Cmd) {}
