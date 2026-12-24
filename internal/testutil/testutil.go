// Package testutil provides shared utilities for testing.
package testutil

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// DirNames returns the names of the entries of dir.
func DirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// Ptr returns a pointer to the given value.
// Useful for creating pointers to literals in test code.
func Ptr[T any](v T) *T {
	return &v
}

// StrPtr returns a pointer to the given string.
func StrPtr(s string) *string {
	return &s
}

// IntPtr returns a pointer to the given int.
func IntPtr(i int) *int {
	return &i
}

// Int32Ptr returns a pointer to the given int32.
func Int32Ptr(i int32) *int32 {
	return &i
}

// Int64Ptr returns a pointer to the given int64.
func Int64Ptr(i int64) *int64 {
	return &i
}

// BoolPtr returns a pointer to the given bool.
func BoolPtr(b bool) *bool {
	return &b
}

// UniqueID returns a unique ID string for use in tests.
func UniqueID(prefix string) string {
	return prefix + "-" + uuid.New().String()[:8]
}

// ToolArgs returns the required arguments of a tool with the JSON schema inputSchema and
// the API path path. It takes each from values by name, and id by the part of path before
// {id}. A test that runs every tool fails here when a new tool needs a new value.
func ToolArgs(t *testing.T, inputSchema []byte, path string, values map[string]any) map[string]any {
	t.Helper()
	var schema struct{ Required []string }
	require.NoError(t, json.Unmarshal(inputSchema, &schema))
	args := map[string]any{}
	for _, name := range schema.Required {
		key := name
		if name == "id" {
			key, _, _ = strings.Cut(path, "{id}")
		}
		require.Contains(t, values, key, "add a value for the argument %s of %s", name, path)
		args[name] = values[key]
	}
	return args
}
