package sqlite_test

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/continua-ai/continua/db/schema"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// openFile opens the SQLite file at path with the connection pragmas the store sets
// (#451).
func openFile(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	return db
}

// platformVersion is the number of platform migrations: the version that Migrate
// records once it applied schema.Platform.
func platformVersion(t *testing.T) int {
	t.Helper()
	names, err := fs.Glob(schema.Platform, "*.sql")
	require.NoError(t, err)
	return len(names)
}

func versionOf(t *testing.T, db *sql.DB, component string) int {
	t.Helper()
	var version int
	require.NoError(t, db.QueryRow("SELECT version FROM schema_versions WHERE component = ?", component).Scan(&version))
	return version
}

func TestMigrateAppliesTheBaselineOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	db := openFile(t, path)

	require.NoError(t, sqlite.Migrate(ctx, db, "platform", schema.Platform))
	assert.Equal(t, platformVersion(t), versionOf(t, db, "platform"))
	var autoVacuum int
	require.NoError(t, db.QueryRow("PRAGMA auto_vacuum").Scan(&autoVacuum))
	assert.Equal(t, 2, autoVacuum, "auto_vacuum is INCREMENTAL")

	// A second start applies nothing and commits no change: data_version changes on
	// one connection only when another connection commits a change to the file.
	watcher, err := openFile(t, path).Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, watcher.Close()) })
	var before, after int
	require.NoError(t, watcher.QueryRowContext(ctx, "PRAGMA data_version").Scan(&before))
	require.NoError(t, sqlite.Migrate(ctx, openFile(t, path), "platform", schema.Platform))
	require.NoError(t, watcher.QueryRowContext(ctx, "PRAGMA data_version").Scan(&after))
	assert.Equal(t, before, after)
	assert.Equal(t, platformVersion(t), versionOf(t, db, "platform"))
}

func TestMigrateKeepsComponentsApart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openFile(t, filepath.Join(t.TempDir(), "continua.db"))
	engine := fstest.MapFS{"0001_init.sql": {Data: []byte("CREATE TABLE engine_runs (id TEXT NOT NULL PRIMARY KEY) STRICT;")}}

	require.NoError(t, sqlite.Migrate(ctx, db, "platform", schema.Platform))
	require.NoError(t, sqlite.Migrate(ctx, db, "engine", engine))
	assert.Equal(t, platformVersion(t), versionOf(t, db, "platform"))
	assert.Equal(t, 1, versionOf(t, db, "engine"))
}

func TestMigrateFromAnEarlierVersion(t *testing.T) {
	t.Parallel()
	file := func(body string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(body)} }
	first := file("CREATE TABLE a (x INTEGER) STRICT;")
	one := fstest.MapFS{"0001_a.sql": first}
	two := fstest.MapFS{"0001_a.sql": first, "0002_b.sql": file("CREATE TABLE b (x INTEGER) STRICT;")}
	// The second statement fails, so the first must roll back with it.
	broken := fstest.MapFS{"0001_a.sql": first, "0002_b.sql": file("CREATE TABLE b (x INTEGER) STRICT; CREATE TABLE a (x INTEGER);")}
	gap := fstest.MapFS{"0001_a.sql": first, "0003_c.sql": file("CREATE TABLE c (x INTEGER) STRICT;")}

	tests := []struct {
		name string
		// installed is what the binary that last opened the file applied.
		installed, migrations fs.FS
		wantErrIs             error
		wantErr               string
		wantVersion           int
		wantTables            []string
	}{
		{name: "applies the pending migration", installed: one, migrations: two, wantVersion: 2, wantTables: []string{"a", "b"}},
		{name: "refuses a file from a newer binary", installed: two, migrations: one, wantErrIs: sqlite.ErrSchemaTooNew, wantVersion: 2, wantTables: []string{"a", "b"}},
		{name: "rolls back a failed migration", installed: one, migrations: broken, wantErr: "table a already exists", wantVersion: 1, wantTables: []string{"a"}},
		{name: "rejects a gap in the numbering", installed: one, migrations: gap, wantErr: "want number 0002", wantVersion: 1, wantTables: []string{"a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			db := openFile(t, filepath.Join(t.TempDir(), "continua.db"))
			require.NoError(t, sqlite.Migrate(ctx, db, "test", tt.installed))

			err := sqlite.Migrate(ctx, db, "test", tt.migrations)
			switch {
			case tt.wantErrIs != nil:
				require.ErrorIs(t, err, tt.wantErrIs)
			case tt.wantErr != "":
				require.ErrorContains(t, err, tt.wantErr)
			default:
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantVersion, versionOf(t, db, "test"))
			var tables []string
			rows, err := db.Query("SELECT name FROM sqlite_schema WHERE type = 'table' AND name != 'schema_versions' ORDER BY name")
			require.NoError(t, err)
			defer rows.Close()
			for rows.Next() {
				var name string
				require.NoError(t, rows.Scan(&name))
				tables = append(tables, name)
			}
			require.NoError(t, rows.Err())
			assert.Equal(t, tt.wantTables, tables)
		})
	}
}

func TestMigrateFromProcessesThatStartTogether(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "continua.db")
	// The first connection switches the new file to WAL. SQLite answers a connection
	// that switches it at the same moment with SQLITE_BUSY, without waiting.
	db := openFile(t, path)
	require.NoError(t, db.Ping())

	errs := make([]error, 4)
	var wg sync.WaitGroup
	for i := range errs {
		process := openFile(t, path)
		wg.Go(func() { errs[i] = sqlite.Migrate(context.Background(), process, "platform", schema.Platform) })
	}
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, platformVersion(t), versionOf(t, db, "platform"))
	var autoVacuum int
	require.NoError(t, db.QueryRow("PRAGMA auto_vacuum").Scan(&autoVacuum))
	assert.Equal(t, 2, autoVacuum, "auto_vacuum is INCREMENTAL")
}

// TestMigrateDiscardsTheConnectionWhenRollbackFails runs a migration that ends the
// transaction itself, so the ROLLBACK after its error fails.
func TestMigrateDiscardsTheConnectionWhenRollbackFails(t *testing.T) {
	t.Parallel()
	db := openFile(t, filepath.Join(t.TempDir(), "continua.db"))
	ends := fstest.MapFS{"0001_ends.sql": {Data: []byte("COMMIT; SELECT * FROM missing")}}
	err := sqlite.Migrate(context.Background(), db, "platform", ends)
	require.ErrorContains(t, err, "no such table: missing")
	assert.ErrorContains(t, err, "no transaction is active")
	assert.NotErrorIs(t, err, sql.ErrConnDone)
	assert.Zero(t, db.Stats().OpenConnections, "the pool keeps no connection")
}

// A caller that stops waiting does not undo a change that has begun: the next one would begin again,
// and on a large file it could never end.
func TestMigrateFinishesAfterItsCallerIsGone(t *testing.T) {
	t.Parallel()
	db := openFile(t, filepath.Join(t.TempDir(), "continua.db"))
	first := fstest.MapFS{"0001_a.sql": {Data: []byte("CREATE TABLE a (n INTEGER) STRICT;")}}
	require.NoError(t, sqlite.Migrate(context.Background(), db, "test", first))

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	slow := fstest.MapFS{"0001_a.sql": first["0001_a.sql"], "0002_b.sql": {Data: []byte(`
		INSERT INTO a WITH RECURSIVE count(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM count WHERE n < 3000000) SELECT max(n) FROM count;`)}}
	require.NoError(t, sqlite.Migrate(ctx, db, "test", slow))
	require.Error(t, ctx.Err(), "the migration took longer than its caller waited")
	assert.Equal(t, 2, versionOf(t, db, "test"))
}
