package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/db/schema"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// TraceExport is what ExportTrace wrote.
type TraceExport struct {
	// TraceID is the trace's trace_id.
	TraceID string
	Spans   int64
	Events  int64
}

// ExportTrace writes one trace to a new SQLite file at dest, in this binary's schema: the
// trace that ref names, its spans with their payloads, their events, its session and its
// project. ref is the trace's id, which the console shows in the trace's URL, or its
// trace_id. A server whose CONTINUA_HOME holds the file as continua.db shows the trace.
// The file has no other trace, and the session counts only this one.
//
// ExportTrace fails with store.ErrNotFound when no trace has that id or trace_id, and
// fails when dest exists, which it leaves as it is. It reads the trace in one
// transaction, so a server may keep writing the store's file meanwhile. The statements
// copy whole rows from the store's file, which ATTACH names in each table; sqlc
// generates no query on an attached file.
func (s *Store) ExportTrace(ctx context.Context, ref, dest string) (export TraceExport, err error) {
	if err := createExclusive(dest); err != nil {
		return TraceExport{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(dest))
		}
	}()
	// The file keeps the default rollback journal, so it is one file once the copy
	// commits. A server that opens it switches it to WAL.
	db, err := sql.Open("sqlite", fileURI(dest)+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return TraceExport{}, fmt.Errorf("open %s: %w", dest, err)
	}
	// Runs before the Remove above: Windows removes no open file.
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := Migrate(ctx, db, "platform", schema.Platform); err != nil {
		return TraceExport{}, err
	}

	// A connection with mode=ro cannot remove the -wal and -shm files of the store. A
	// read connection of the store, which Close closes last, does.
	var tables int
	if err := s.read.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables); err != nil {
		return TraceExport{}, fmt.Errorf("read %s: %w", s.path, err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return TraceExport{}, fmt.Errorf("open %s: %w", dest, err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS src", fileURI(s.path)+"?mode=ro"); err != nil {
		return TraceExport{}, fmt.Errorf("attach %s: %w", s.path, err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return TraceExport{}, fmt.Errorf("begin the export: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	trace, err := findExportTrace(ctx, tx, ref)
	if err != nil {
		return TraceExport{}, err
	}
	export.TraceID = trace.traceID
	// The trace goes in last: the span triggers then find no trace to add each span to,
	// and the trace keeps the totals it has in the store. The foreign keys of the spans,
	// the events and the trace are checked at the commit.
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return TraceExport{}, fmt.Errorf("defer the foreign keys: %w", err)
	}
	copies := []struct {
		table, column string
		key           any
		rows          *int64
	}{
		{table: "projects", column: "id", key: trace.projectID},
		// A trace without a session copies no session.
		{table: "sessions", column: "id", key: trace.sessionID},
		{table: "spans", column: "trace_id", key: trace.id, rows: &export.Spans},
		{table: "span_events", column: "trace_id", key: trace.id, rows: &export.Events},
		{table: "traces", column: "id", key: trace.id},
	}
	for _, c := range copies {
		res, err := tx.ExecContext(ctx,
			fmt.Sprintf("INSERT INTO main.%[1]s SELECT * FROM src.%[1]s WHERE %[2]s = ?", c.table, c.column), c.key)
		if err != nil {
			return TraceExport{}, fmt.Errorf("copy the %s of trace %s: %w", c.table, trace.id, err)
		}
		if c.rows != nil {
			if *c.rows, err = res.RowsAffected(); err != nil {
				return TraceExport{}, fmt.Errorf("count the %s of trace %s: %w", c.table, trace.id, err)
			}
		}
	}
	if err := platformsqlite.New(tx).IndexNewRows(ctx); err != nil {
		return TraceExport{}, fmt.Errorf("index the export of trace %s: %w", trace.id, err)
	}
	if err := tx.Commit(); err != nil {
		return TraceExport{}, fmt.Errorf("commit the export of trace %s: %w", trace.id, err)
	}
	return export, nil
}

// exportTrace holds the keys of the trace that ExportTrace copies.
type exportTrace struct {
	id, projectID, traceID string
	sessionID              sql.NullString
}

// findExportTrace finds the trace whose id is ref or, when no trace has that id, the one
// trace whose trace_id is ref. Two projects may each have a trace with one trace_id.
func findExportTrace(ctx context.Context, tx *sql.Tx, ref string) (exportTrace, error) {
	for _, column := range []string{"id", "trace_id"} {
		rows, err := tx.QueryContext(ctx,
			"SELECT id, project_id, session_id, trace_id FROM src.traces WHERE "+column+" = ?", ref)
		if err != nil {
			return exportTrace{}, fmt.Errorf("find trace %q: %w", ref, err)
		}
		var found []exportTrace
		for rows.Next() {
			var trace exportTrace
			if err := rows.Scan(&trace.id, &trace.projectID, &trace.sessionID, &trace.traceID); err != nil {
				_ = rows.Close()
				return exportTrace{}, fmt.Errorf("find trace %q: %w", ref, err)
			}
			found = append(found, trace)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return exportTrace{}, fmt.Errorf("find trace %q: %w", ref, err)
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		}
		ids := make([]string, len(found))
		for i, trace := range found {
			ids[i] = trace.id
		}
		return exportTrace{}, fmt.Errorf("%d traces have trace_id %q, one in each of their projects: "+
			"export one by its id (%s)", len(found), ref, strings.Join(ids, ", "))
	}
	return exportTrace{}, fmt.Errorf("no trace has id or trace_id %q: %w", ref, store.ErrNotFound)
}
