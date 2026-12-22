package main

import (
	"bytes"
	"context"
	"database/sql"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/schema"
	engineschema "github.com/continua-ai/continua/db/schema/engine"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// doctor reports the version, the data file, its schema, whether a program has it open,
// the port and the engine, and changes nothing: before the first start it creates no
// file (#467).
func TestDoctorOnSQLite(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")

	out, err := runCommand(t, nil, "doctor")
	require.NoError(t, err, out)
	for _, want := range []string{
		"Version:  dev (commit unknown, built unknown)\n",
		"Data:     " + filepath.Join(home, "continua.db") + " (not created yet: continua creates it at the first start)\n",
		"Engine:   journal: no engine tables yet, continua creates them at the first engine write. " +
			goWorkflowsNeedPostgres + "\n",
		"Port:     127.0.0.1:0 is free\n",
	} {
		assert.Contains(t, out, want)
	}
	assert.NoDirExists(t, home, "doctor must not create CONTINUA_HOME")

	platformFiles, err := fs.Glob(schema.Platform, "*.sql")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "continua.db"), nil, 0o600))
	out, err = runCommand(t, nil, "doctor")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Schema:   not migrated yet: continua applies platform "+
		strconv.Itoa(len(platformFiles))+" at the next start\n")

	runDemoCommand(t)
	var serveOut bytes.Buffer
	_, stop := startServer(t, serveOptions{out: &serveOut})
	consoleURL, port := requireRunningAt(t, serveOut.String())
	t.Setenv("PORT", strconv.Itoa(port))
	out, err = runCommand(t, nil, "doctor")
	require.NoError(t, err, out)
	for _, want := range []string{
		"Data:     " + filepath.Join(home, "continua.db") + "\n",
		"Size:     ",
		"Schema:   platform " + strconv.Itoa(len(platformFiles)) + "\n",
		"In use:   yes: a server or another program has the file open\n",
		"Port:     127.0.0.1:" + strconv.Itoa(port) + " is in use by a Continua server: " + consoleURL +
			" (it may use another data folder)\n",
	} {
		assert.Contains(t, out, want)
	}

	stop()
	out, err = runCommand(t, nil, "doctor")
	require.NoError(t, err, out)
	assert.Contains(t, out, "In use:   no\n")
}

// goWorkflowsNeedPostgres ends doctor's Engine line on SQLite.
const goWorkflowsNeedPostgres = "Go workflows need Postgres (DATABASE_URL): every /v1/engine request " +
	"answers 501 engine_unavailable"

// On SQLite doctor reports the journal of engine v2: no engine tables before the first
// engine write, then their schema version. Go workflows need Postgres (#693).
func TestDoctorReportsTheJournal(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(home, "continua.db"))
	require.NoError(t, err)
	require.NoError(t, db.Close())

	out, err := runCommand(t, nil, "doctor")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Engine:   journal: no engine tables yet, continua creates them at the first engine "+
		"write. "+goWorkflowsNeedPostgres+"\n")

	engineFiles, err := fs.Glob(engineschema.Migrations, "*.sql")
	require.NoError(t, err)
	db, err = sqlite.Open(ctx, filepath.Join(home, "continua.db"))
	require.NoError(t, err)
	require.NoError(t, journal.New(db).Migrate(ctx))
	require.NoError(t, db.Close())

	out, err = runCommand(t, nil, "doctor")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Engine:   journal: engine schema "+strconv.Itoa(len(engineFiles))+". "+
		goWorkflowsNeedPostgres+"\n")
}

// A file whose platform or engine schema is newer than this binary is a problem.
func TestDoctorReportsANewerSchema(t *testing.T) {
	for _, component := range []string{"platform", "engine"} {
		t.Run(component, func(t *testing.T) {
			home := setSQLiteServeTestEnv(t)
			db, err := sqlite.Open(context.Background(), filepath.Join(home, "continua.db"))
			require.NoError(t, err)
			require.NoError(t, db.WithEngineTx(context.Background(), func(tx *sql.Tx, _ store.Tx) error {
				_, err := tx.Exec("INSERT OR REPLACE INTO schema_versions (component, version) VALUES (?, 99)", component)
				return err
			}))
			require.NoError(t, db.Close())

			out, err := runCommand(t, nil, "doctor")
			require.Error(t, err)
			assert.Contains(t, out, component+" 99")
			assert.Contains(t, out, "this binary knows "+component+" ")
			assert.Contains(t, out, "run a newer continua")
		})
	}
}

// A file that is not an SQLite database is a problem, and doctor names the way out
// (#665).
func TestDoctorOnAFileThatIsNotADatabase(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	path := filepath.Join(home, "continua.db")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("not a database "), 512), 0o600))

	out, err := runCommand(t, nil, "doctor")
	require.EqualError(t, err, "doctor found 1 problem(s)")
	assert.Regexp(t, `Schema:   PROBLEM: .*file is not a database.*: run continua reset to start over `+
		`\(this deletes the data\)\n`, out)
}

// A port that another program holds is a problem only when PORT names it: without
// PORT the server takes the next free port.
func TestDoctorReportsAPortThatAnotherProgramHolds(t *testing.T) {
	setSQLiteServeTestEnv(t)
	other := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	otherURL, err := url.Parse(other.URL)
	require.NoError(t, err)
	t.Setenv("PORT", otherURL.Port())

	out, err := runCommand(t, nil, "doctor")
	require.EqualError(t, err, "doctor found 1 problem(s)")
	assert.Contains(t, out, "Port:     PROBLEM: "+otherURL.Host+" is in use by another program, and PORT is set, "+
		"so continua cannot start")
}

// With DATABASE_URL doctor reports the Postgres database, and a database it cannot reach
// is a problem.
func TestDoctorOnPostgres(t *testing.T) {
	setSQLiteServeTestEnv(t)
	t.Setenv("DATABASE_URL", "postgres://continua:secret@127.0.0.1:1/continua?sslmode=disable&connect_timeout=5")
	out, err := runCommand(t, nil, "doctor")
	require.EqualError(t, err, "doctor found 1 problem(s)")
	assert.Contains(t, out, "Data:     Postgres database continua on 127.0.0.1:1 (DATABASE_URL)\n")
	assert.Contains(t, out, "Database: PROBLEM: cannot connect")
	assert.Contains(t, out, "Engine:   Go workflows can run: DATABASE_URL is set\n")
	assert.NotContains(t, out, "secret")

	db := newIsolatedPlatformTestDatabase(t)
	t.Setenv("DATABASE_URL", db.databaseURL)
	out, err = runCommand(t, nil, "doctor")
	require.NoError(t, err, out)
	assert.Regexp(t, `Schema:   platform \d+\n`, out)
	assert.Contains(t, out, "Schema:   engine: none yet\n")
	assert.Contains(t, out, "Size:     ")

	_, err = db.pool.Exec(context.Background(), "UPDATE schema_migrations SET version = 999999")
	require.NoError(t, err)
	out, err = runCommand(t, nil, "doctor")
	require.EqualError(t, err, "doctor found 1 problem(s)")
	assert.Regexp(t, `Schema:   PROBLEM: platform 999999: this binary knows platform \d+, so it cannot migrate `+
		`the database: run a newer continua\n`, out)
}

// The report about the coding agents section needs its file, and does not create it.
func TestDoctorReport(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	out, err := runCommand(t, nil, "doctor", "--report")
	require.ErrorContains(t, err, "no session histories", out)
	assert.NoDirExists(t, home)

	db, err := coding.Open(t.Context(), filepath.Join(home, "coding.db"))
	require.NoError(t, err)
	require.NoError(t, db.Close())
	out, err = runCommand(t, nil, "doctor", "--report")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Sessions: 0, text stored: true, text kept for 90 days\n")
	assert.NotContains(t, out, home)
}
