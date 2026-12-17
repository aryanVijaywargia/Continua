//go:build !darwin && !linux

package shim

import "errors"

// readProcess is not there for Windows and the BSDs yet. There a shim sends no process chain,
// so it joins the run of `continua run` only when the agent passes CONTINUA_RUN_ID to it, and
// does not find its agent.
func readProcess(int) (process, error) { return process{}, errors.ErrUnsupported }

func stdio(int, int) (string, error) { return "", errors.ErrUnsupported }

func bootID() (string, error) { return "", errors.ErrUnsupported }
