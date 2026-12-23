//go:build !windows

package opencode

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A project that came from somewhere else can have anything in place of its config, and that must not stop
// the reader.
func TestServersOf_WhatIsNoConfig(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600))
	}
	require.NoError(t, os.Mkdir(filepath.Join(folder, ".opencode"), 0o700))
	require.NoError(t, syscall.Mkfifo(filepath.Join(folder, "config.json"), 0o600))
	require.NoError(t, os.Symlink("config.json", filepath.Join(folder, "opencode.jsonc")))
	write("opencode.json", `{"mcp":{"large":{}}}`+strings.Repeat(" ", maxConfig))
	write(".opencode/opencode.json", `{"mcp":{"notes":{}}}`)
	assert.Equal(t, []string{"notes"}, serversOf(configsIn(folder)))
}
