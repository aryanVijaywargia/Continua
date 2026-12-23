package skilltest

import "golang.org/x/sys/unix"

// cloneTree copies a whole folder at once. The disk of a Mac can do it without taking room for the files.
func cloneTree(from, to string) error { return unix.Clonefile(from, to, unix.CLONE_NOFOLLOW) }
