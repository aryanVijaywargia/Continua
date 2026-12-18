//go:build !darwin && !linux

package proc

import "errors"

// Read is not there for Windows and the BSDs yet.
func Read(int) (Info, error) { return Info{}, errors.ErrUnsupported }
