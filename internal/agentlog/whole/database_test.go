package whole

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// agentDatabase returns a database as an agent has it, and a connection of the agent.
func agentDatabase(t *testing.T) (name string, agent *sql.DB) {
	t.Helper()
	name = filepath.Join(t.TempDir(), "agent #1.db")
	agent, err := sql.Open("sqlite", name)
	require.NoError(t, err)
	agent.SetMaxOpenConns(1)
	run(t, agent, `PRAGMA journal_mode = wal`)
	run(t, agent, `CREATE TABLE notes (n integer)`)
	run(t, agent, `INSERT INTO notes VALUES (1)`)
	t.Cleanup(func() { _ = agent.Close() })
	return name, agent
}

func run(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	_, err := db.Exec(query)
	require.NoError(t, err)
}

func count(d *Database) (n int, err error) {
	return n, d.Each(func(rows *sql.Rows) error { return rows.Scan(&n) }, `SELECT count(*) FROM notes`)
}

func TestReadDatabase_AnAgentHasItOpen(t *testing.T) {
	t.Parallel()
	name, agent := agentDatabase(t)
	// The journal is there and empty, as after the agent moved its rows to the database.
	run(t, agent, `PRAGMA wal_checkpoint(truncate)`)
	journal, err := os.Stat(name + "-wal")
	require.NoError(t, err)
	require.Zero(t, journal.Size())
	require.NoError(t, ReadDatabase(name, func(d *Database) error {
		before, err := count(d)
		require.NoError(t, err)
		run(t, agent, `INSERT INTO notes VALUES (2)`) // It does not wait for the reader.
		_, err = agent.Exec(`PRAGMA wal_checkpoint(passive)`)
		require.NoError(t, err)
		after, err := count(d)
		assert.Equal(t, []int{1, 1}, []int{before, after}, "one moment for the whole read")
		return err
	}))
	require.NoError(t, ReadDatabase(name, func(d *Database) error {
		n, err := count(d)
		assert.Equal(t, 2, n)
		return err
	}))
}

func TestReadDatabase_AnAgentStartsDuringTheRead(t *testing.T) {
	t.Parallel()
	name, agent := agentDatabase(t)
	require.NoError(t, agent.Close())
	require.NoFileExists(t, name+"-wal")
	tries, n := 0, 0
	require.NoError(t, ReadDatabase(name, func(d *Database) (err error) {
		if tries++; tries == 1 {
			agent, err := sql.Open("sqlite", name)
			require.NoError(t, err)
			run(t, agent, `INSERT INTO notes VALUES (2)`)
			require.NoError(t, agent.Close())
		}
		n, err = count(d)
		return err
	}))
	assert.Equal(t, []int{2, 2}, []int{tries, n}, "it is read again with the new row")

	entries, err := os.ReadDir(filepath.Dir(name))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "the reader leaves no files")
}

func TestReadDatabase_NoFile(t *testing.T) {
	t.Parallel()
	err := ReadDatabase(filepath.Join(t.TempDir(), "none.db"), func(*Database) error { return nil })
	require.ErrorIs(t, err, os.ErrNotExist)
}
