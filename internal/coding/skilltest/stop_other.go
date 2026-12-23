//go:build !unix

package skilltest

import (
	"os"
	"os/exec"
)

// StopWithChildren does nothing here: Claude Code has no sandbox on Windows, so no run starts.
func StopWithChildren(*exec.Cmd) {}

func StopRest(*exec.Cmd) {}

func lockFile(*os.File) error { return nil }

func unlockFile(file *os.File) error { return file.Close() }
