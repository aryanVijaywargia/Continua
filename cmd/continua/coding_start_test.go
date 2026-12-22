package main

import (
	"bytes"
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/filelock"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// A server starts on a file of an earlier version, however long the change of the file takes: here
// another program keeps it from its work for longer than all start hooks may take. A second server
// that starts at the same time waits for the first one.
func TestServeChangesALargeCodingFile(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	ctx := context.Background()
	path := filepath.Join(home, "coding.db")
	names, err := fs.Glob(codingFile.Migrations, "*.sql")
	require.NoError(t, err)
	latest := len(names)
	earlier := sqlite.Component{Name: codingFile.Name, Migrations: fstest.MapFS{}}
	for _, name := range names[:latest-1] {
		body, err := fs.ReadFile(codingFile.Migrations, name)
		require.NoError(t, err)
		earlier.Migrations.(fstest.MapFS)[name] = &fstest.MapFile{Data: body}
	}
	file, err := sqlite.OpenFile(ctx, path, earlier)
	require.NoError(t, err)
	require.NoError(t, file.Close())

	const limit = 2 * time.Second
	unlock, err := filelock.Lock(ctx, path+".write.lock")
	require.NoError(t, err)
	time.AfterFunc(limit+limit/4, unlock)

	type server struct {
		app *fx.App
		out bytes.Buffer
		err error
	}
	started := make(chan *server)
	start := func() {
		s := &server{}
		s.app = newServerApp(serveOptions{out: &s.out}, fx.StartTimeout(limit))
		if s.err = s.app.Err(); s.err == nil {
			startCtx, cancel := context.WithTimeout(ctx, s.app.StartTimeout())
			defer cancel()
			s.err = s.app.Start(startCtx)
		}
		started <- s
	}
	const servers = 2
	for range servers {
		go start()
	}
	for range servers {
		s := <-started
		require.NoError(t, s.err)
		assert.Contains(t, s.out.String(), "Changing "+path+" (")
		requireRunningAt(t, s.out.String())
		require.NoError(t, s.app.Stop(ctx))
	}
	versions, err := sqlite.SchemaVersions(ctx, path)
	require.NoError(t, err)
	assert.Equal(t, latest, versions[codingFile.Name])

	go start()
	s := <-started
	require.NoError(t, s.err)
	assert.NotContains(t, s.out.String(), "Changing", "the file is up to date")
	require.NoError(t, s.app.Stop(ctx))
}
