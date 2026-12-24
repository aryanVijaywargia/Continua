package main

import (
	"context"
	"database/sql/driver"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sqlitedriver "modernc.org/sqlite"
)

// writableFiles are the data source names of the connections of this process that can
// change their file.
var writableFiles struct {
	sync.Mutex
	names []string
}

func init() {
	sqlitedriver.RegisterConnectionHook(func(conn sqlitedriver.ExecQuerierContext, name string) error {
		rows, err := conn.QueryContext(context.Background(), "PRAGMA query_only", nil)
		if err != nil {
			return err
		}
		queryOnly := make([]driver.Value, 1)
		if err := rows.Next(queryOnly); err != nil {
			return err
		}
		if queryOnly[0] == int64(0) {
			writableFiles.Lock()
			writableFiles.names = append(writableFiles.names, name)
			writableFiles.Unlock()
		}
		return rows.Close()
	})
}

// Only the server opens the SQLite file for writing (#612). Each command runs here on the
// file of a server that is another process.
func TestOnlyTheServerOpensTheFileForWriting(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	path := filepath.Join(home, "continua.db")
	server, url := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", url)
	t.Chdir(t.TempDir())
	writes := func(run func()) (names []string) {
		writableFiles.Lock()
		writableFiles.names = nil
		writableFiles.Unlock()
		run()
		writableFiles.Lock()
		defer writableFiles.Unlock()
		for _, name := range writableFiles.names {
			if strings.Contains(name, path) {
				names = append(names, name)
			}
		}
		return names
	}

	// The commands that fail say so before they open the file.
	commands := []struct {
		args    string
		stdin   string
		wantErr string
	}{
		{args: "demo"},
		{args: "doctor"},
		{args: "engine policy show"},
		{args: "engine policy test payments refund"},
		{args: "engine policy apply -f -", stdin: "version: 1\n"},
		{args: "engine gates"},
		{args: "engine decide 01890000-0000-7000-8000-000000000000 --reject", wantErr: "no gate"},
		{args: "engine undo --run 01890000-0000-7000-8000-000000000000", wantErr: "record not found"},
		{args: "export demo-code-review-agent"},
		{args: "mcp serve --project demo", stdin: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_traces","arguments":{}}}
`},
		{args: "mcp wrap --name none -- continua-no-such-command", wantErr: "continua-no-such-command"},
		{args: "mcp add --url https://example.com/mcp notion"},
		{args: "mcp list"},
		{args: "mcp remove notion"},
		{args: "migrate up", wantErr: "DATABASE_URL"},
		{args: "migrate down", wantErr: "DATABASE_URL"},
		{args: "migrate force 1", wantErr: "DATABASE_URL"},
		{args: "run -- continua-no-such-command", wantErr: "exit status 127"},
		{args: "tools list"},
		{args: "tools call list_traces --project demo"},
		{args: "version"},
		{args: "reset --yes", wantErr: "has " + path + " open"},
	}
	ran := map[*cobra.Command]bool{}
	root := newRootCmd()
	for _, c := range commands {
		args := strings.Fields(c.args)
		cmd, _, err := root.Find(args)
		require.NoError(t, err, c.args)
		ran[cmd] = true
		opened := writes(func() {
			_, err := runCommand(t, strings.NewReader(c.stdin), args...)
			if c.wantErr != "" {
				assert.ErrorContains(t, err, c.wantErr, c.args)
				return
			}
			assert.NoError(t, err, c.args)
		})
		assert.Empty(t, opened, c.args)
	}
	server.kill()
	assert.Empty(t, writes(func() {
		_, err := runCommand(t, nil, "reset", "--yes")
		require.NoError(t, err)
	}), "reset with no server")
	assert.NotEmpty(t, writes(func() { startServer(t, serveOptions{out: t.Output()}) }), "the server")

	// A new command must be in the list above.
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
		if cmd.Runnable() && cmd != root && cmd.Name() != "serve" {
			assert.True(t, ran[cmd], "%s is not in the list of this test", cmd.CommandPath())
		}
	}
	walk(root)
}
