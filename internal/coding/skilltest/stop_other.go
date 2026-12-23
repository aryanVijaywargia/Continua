//go:build !unix

package skilltest

import (
	"os"
	"os/exec"
)

// stopWithChildren does nothing here: Claude Code has no sandbox on Windows, so no run starts.
func stopWithChildren(*exec.Cmd) {}

func stopRest(*exec.Cmd) {}

func lockFile(*os.File) error { return nil }

func unlockFile(file *os.File) error { return file.Close() }
