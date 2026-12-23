//go:build !darwin

package skilltest

import "errors"

// cloneTree is only for macOS.
func cloneTree(_, _ string) error { return errors.ErrUnsupported }
