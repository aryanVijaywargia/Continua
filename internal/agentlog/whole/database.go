package whole

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"slices"

	_ "modernc.org/sqlite" // The driver.
)

// Database is a SQLite database of an agent, open for reading, as it is at one moment.
type Database struct {
	tx *sql.Tx
	// columns has those of each table that was asked for.
	columns map[string][]string
}

// readTries is how often ReadDatabase starts again when the agent writes to a database that it did not have
// open before.
const readTries = 3

// ReadDatabase opens a database of an agent and calls read, which can be called again and then has to forget
// what it read before. The agent can write to the database at the same time.
//
// It never changes the database. After a crash of the agent SQLite can leave the files beside it that a reader
// needs, and the agent uses them again. When there is no journal, no program has the database open, and SQLite
// would make the files that a reader beside a writer needs. So it then reads the file as one that nobody
// changes, and looks afterwards whether that was true.
func ReadDatabase(name string, read func(*Database) error) error {
	for try := 1; ; try++ {
		_, err := os.Stat(name + "-wal")
		alone := errors.Is(err, fs.ErrNotExist)
		before, err := os.Stat(name)
		if err != nil {
			return err
		}
		err = readOnce(name, alone, read)
		if !alone {
			return err
		}
		after, statErr := os.Stat(name)
		if statErr != nil {
			return errors.Join(err, statErr)
		}
		if after.Size() == before.Size() && after.ModTime().Equal(before.ModTime()) {
			return err
		}
		if try == readTries {
			return errors.Join(err, errors.New("read a database of an agent: it changed at each try"))
		}
	}
}

func readOnce(name string, alone bool, read func(*Database) error) (err error) {
	mode := "mode=ro&_pragma=busy_timeout(2000)"
	if alone {
		mode = "mode=ro&immutable=1"
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: name}).EscapedPath()+"?"+mode+"&_pragma=query_only(1)")
	if err != nil {
		return fmt.Errorf("open a database of an agent: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("open a database of an agent: %w", err)
	}
	defer func() { err = errors.Join(err, tx.Rollback()) }()
	return read(&Database{tx: tx, columns: map[string][]string{}})
}

// Each calls scan for each row of a query.
func (d *Database) Each(scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := d.tx.QueryContext(context.Background(), query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Has reports whether the database has a table with these columns. Another version of the agent can lack it.
func (d *Database) Has(table string, columns ...string) (bool, error) {
	have, ok := d.columns[table]
	if !ok {
		err := d.Each(func(rows *sql.Rows) error {
			var name string
			err := rows.Scan(&name)
			have = append(have, name)
			return err
		}, `SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			return false, err
		}
		d.columns[table] = have
	}
	for _, column := range columns {
		if !slices.Contains(have, column) {
			return false, nil
		}
	}
	return len(have) > 0, nil
}
