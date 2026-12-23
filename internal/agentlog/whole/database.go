package whole

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"

	_ "modernc.org/sqlite" // The driver.
)

// Database is a SQLite database of an agent, open for reading, as it is at one moment.
type Database struct {
	db *sql.DB
	tx *sql.Tx
	// columns has those of each table that was asked for.
	columns map[string][]string
}

// OpenDatabase opens a database of an agent. It changes nothing in the folder: when the database has no
// journal, no program has it open, and SQLite must not make the files that a reader beside a writer needs.
func OpenDatabase(name string) (*Database, error) {
	mode := "mode=ro&_pragma=busy_timeout(2000)"
	if info, err := os.Stat(name + "-wal"); err != nil || info.Size() == 0 {
		mode = "mode=ro&immutable=1"
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: name}).EscapedPath()+"?"+mode+"&_pragma=query_only(1)")
	if err != nil {
		return nil, fmt.Errorf("open a database of an agent: %w", err)
	}
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open a database of an agent: %w", err), db.Close())
	}
	return &Database{db: db, tx: tx, columns: map[string][]string{}}, nil
}

// Close closes the database.
func (d *Database) Close() error { return errors.Join(d.tx.Rollback(), d.db.Close()) }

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
