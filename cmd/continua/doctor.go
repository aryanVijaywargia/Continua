package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/spf13/cobra"

	pgmigrations "github.com/continua-ai/continua/db/platform/migrations/postgres"
	"github.com/continua-ai/continua/db/schema"
	codingschema "github.com/continua-ai/continua/db/schema/coding"
	engineschema "github.com/continua-ai/continua/db/schema/engine"
	enginemigrations "github.com/continua-ai/continua/engine/db/migrations/postgres"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

const (
	// doctorTimeout bounds the database connection.
	doctorTimeout = 5 * time.Second
	// healthTimeout bounds a health request: a server on this machine answers at once,
	// and another program on the port may never answer.
	healthTimeout = 2 * time.Second
)

func doctorCmd() *cobra.Command {
	var report bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the version, the data, the port and the engine",
		Long: `Print the version, where the data is and its size, the schema versions, whether
a program has the SQLite file open, whether the port is free or a Continua server answers
on it, and the engine: on SQLite the version of the engine journal's tables, and whether
Go workflows can run. When there is a file of the coding agents section, it prints its size
and schema version too. It exits with status 1 when a check finds a problem that stops the
server, the engine or that section from starting.

doctor writes no data: it does not create the SQLite file and applies no migration. When
no program has the file open and a crash left its WAL file behind, SQLite moves that WAL
into the file as doctor's check closes it, as the next start would. The data stays the
same.

With --report it prints something else: how well Continua reads the session histories of your
coding agents, for a bug report. It has only counts and version numbers, and no text, path or
name from a history.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if report {
				return runCodingReport(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr())
			}
			return runDoctor(cmd.Context(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&report, "report", false, "print only counts about the coding agents section, safe to share")
	return cmd
}

// runCodingReport prints the report of the coding agents section. It opens the section's file
// as the server does, and creates none.
func runCodingReport(ctx context.Context, out, notes io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	path := cfg.Database.CodingFile()
	if _, err := os.Stat(path); path == "" || errors.Is(err, fs.ErrNotExist) {
		return errors.New("there are no session histories of coding agents yet: start continua and open Coding agents")
	}
	announceMigration(ctx, notes, path, codingFile)
	db, err := coding.Open(ctx, path)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Continua %s (commit %s)\n", version, commit)
	return errors.Join(db.WriteReport(ctx, out), db.Close())
}

// doctorReport prints the checks' lines and counts the problems.
type doctorReport struct {
	out      io.Writer
	problems int
}

func (r *doctorReport) line(label, format string, args ...any) {
	fmt.Fprintf(r.out, "%-10s%s\n", label+":", fmt.Sprintf(format, args...))
}

func (r *doctorReport) problem(label, format string, args ...any) {
	r.problems++
	r.line(label, "PROBLEM: "+format, args...)
}

func runDoctor(ctx context.Context, out io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	r := &doctorReport{out: out}
	r.line("Version", "%s (commit %s, built %s)", version, commit, date)
	if cfg.Database.URL == "" {
		doctorJournal(r, doctorSQLite(ctx, r, cfg.Database.Path))
		doctorCoding(ctx, r, cfg.Database.CodingFile())
	} else {
		doctorPostgres(ctx, r, cfg.Database)
		r.line("Engine", "Go workflows can run: DATABASE_URL is set")
	}
	doctorPort(ctx, r, &cfg.Server)
	if r.problems > 0 {
		return fmt.Errorf("doctor found %d problem(s)", r.problems)
	}
	return nil
}

// doctorSQLite reports the SQLite file at path and returns the schema versions that it
// read: none for a file that does not exist yet, and nil when it cannot read them.
func doctorSQLite(ctx context.Context, r *doctorReport, path string) map[string]int {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		r.line("Data", "%s (not created yet: continua creates it at the first start)", path)
		return map[string]int{}
	}
	r.line("Data", "%s", path)
	file, wal, err := sqlite.Sizes(path)
	if err != nil {
		r.problem("Size", "%v", err)
	} else {
		r.line("Size", "%s (the file %s, its WAL %s)", byteSize(file+wal), byteSize(file), byteSize(wal))
	}

	known, err := fs.Glob(schema.Platform, "*.sql")
	if err != nil {
		r.problem("Schema", "%v", err)
		return nil
	}
	knownEngine, err := fs.Glob(engineschema.Migrations, "*.sql")
	if err != nil {
		r.problem("Schema", "%v", err)
		return nil
	}
	versions, err := sqlite.SchemaVersions(ctx, path)
	if err != nil {
		versions = nil
	}
	switch platform := versions["platform"]; {
	case sqlite.IsNotADatabase(err):
		r.problem("Schema", "%v: run continua reset to start over (this deletes the data)", err)
	case err != nil:
		r.problem("Schema", "%v", err)
	case len(versions) == 0:
		r.line("Schema", "not migrated yet: continua applies platform %d at the next start", len(known))
	case platform > len(known):
		r.problem("Schema", "%s: this binary knows platform %d, so it cannot open the file: "+
			"run a newer continua", schemaLine(versions), len(known))
	case versions["engine"] > len(knownEngine):
		r.problem("Schema", "%s: this binary knows engine %d, so it cannot use the engine's data: "+
			"run a newer continua", schemaLine(versions), len(knownEngine))
	case platform < len(known):
		r.line("Schema", "%s: continua applies platform %d at the next start", schemaLine(versions), len(known))
	default:
		r.line("Schema", "%s", schemaLine(versions))
	}

	inUse, err := sqlite.InUse(ctx, path)
	switch {
	case err != nil:
		r.problem("In use", "%v", err)
	case inUse:
		r.line("In use", "yes: a server or another program has the file open")
	default:
		r.line("In use", "no")
	}
	return versions
}

// doctorJournal reports the engine of a server that stores its data in SQLite: the schema
// version of the engine v2 journal in the file, from versions, and that Go workflows
// cannot run. With no versions (nil) it reports only the latter: the Schema line has the
// problem.
func doctorJournal(r *doctorReport, versions map[string]int) {
	const goWorkflows = "Go workflows need Postgres (DATABASE_URL): every /v1/engine request " +
		"answers 501 engine_unavailable"
	version, ok := versions["engine"]
	switch {
	case versions == nil:
		r.line("Engine", "%s", goWorkflows)
	case !ok:
		r.line("Engine", "journal: no engine tables yet, continua creates them at the first engine write. %s",
			goWorkflows)
	default:
		r.line("Engine", "journal: engine schema %d. %s", version, goWorkflows)
	}
}

// doctorCoding reports the file of the coding agents section. Without the user's consent
// there is none, and nothing to report. A problem with it does not stop the server, but its
// data cannot be read.
func doctorCoding(ctx context.Context, r *doctorReport, path string) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return
	}
	file, wal, err := sqlite.Sizes(path)
	if err != nil {
		r.problem("Coding", "%v", err)
		return
	}
	known, err := fs.Glob(codingschema.Migrations, "*.sql")
	if err != nil {
		r.problem("Coding", "%v", err)
		return
	}
	versions, err := sqlite.SchemaVersions(ctx, path)
	switch version := versions[coding.SchemaComponent]; {
	case sqlite.IsNotADatabase(err):
		r.problem("Coding", "%s: %v: run continua reset to start over (this deletes the data)", path, err)
	case err != nil:
		r.problem("Coding", "%s: %v", path, err)
	case version > len(known):
		r.problem("Coding", "%s has coding schema %d, this binary knows %d: run a newer continua", path, version, len(known))
	default:
		r.line("Coding", "%s, %s, coding schema %d", path, byteSize(file+wal), version)
	}
}

// schemaLine lists the schema version of each component, such as "platform 1".
func schemaLine(versions map[string]int) string {
	parts := make([]string, 0, len(versions))
	for component, version := range versions {
		parts = append(parts, component+" "+strconv.Itoa(version))
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}

// doctorPostgres reports the database at DATABASE_URL: its size and the versions that
// golang-migrate recorded for the platform and the engine.
func doctorPostgres(ctx context.Context, r *doctorReport, db config.DatabaseConfig) {
	r.line("Data", "%s", dataLocation(db))
	ctx, cancel := context.WithTimeout(ctx, doctorTimeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, db.URL)
	if err != nil {
		r.problem("Database", "cannot connect: %v", err)
		return
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	var size int64
	if err := conn.QueryRow(ctx, "SELECT pg_database_size(current_database())").Scan(&size); err != nil {
		r.problem("Size", "%v", err)
	} else {
		r.line("Size", "%s", byteSize(size))
	}
	for _, component := range []struct {
		name, table string
		source      fs.FS
		// when says when continua applies the component's pending migrations.
		when string
	}{
		{name: "platform", table: "schema_migrations", source: pgmigrations.Migrations, when: "at the next start"},
		{name: "engine", table: "engine_schema_migrations", source: enginemigrations.Migrations,
			when: "at the first engine request"},
	} {
		known, err := latestMigration(component.source)
		if err != nil {
			r.problem("Schema", "%s: %v", component.name, err)
			continue
		}
		var exists, dirty bool
		var version int64
		err = conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", component.table).Scan(&exists)
		if err == nil && exists {
			err = conn.QueryRow(ctx, "SELECT version, dirty FROM "+component.table).Scan(&version, &dirty)
		}
		switch {
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			r.problem("Schema", "%s: %v", component.name, err)
		case !exists || err != nil:
			r.line("Schema", "%s: none yet", component.name)
		case dirty:
			r.problem("Schema", "%s %d is dirty: a migration failed (see continua migrate force)", component.name, version)
		case version > known:
			r.problem("Schema", "%[1]s %[2]d: this binary knows %[1]s %[3]d, so it cannot migrate the database: "+
				"run a newer continua", component.name, version, known)
		case version < known:
			r.line("Schema", "%[1]s %[2]d: continua applies %[1]s %[3]d %[4]s", component.name, version, known,
				component.when)
		default:
			r.line("Schema", "%s %d", component.name, version)
		}
	}
}

// latestMigration returns the highest version of the golang-migrate files in source.
func latestMigration(source fs.FS) (int64, error) {
	names, err := fs.Glob(source, "*.up.sql")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, name := range names {
		number, _, _ := strings.Cut(name, "_")
		version, err := strconv.ParseInt(number, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("migration %s: %w", name, err)
		}
		latest = max(latest, version)
	}
	return latest, nil
}

// doctorPort reports whether the server's port is free, and which Continua servers answer
// when it is not. A Continua server may use another CONTINUA_HOME: doctor cannot tell.
func doctorPort(ctx context.Context, r *doctorReport, server *config.ServerConfig) {
	address := server.Address()
	listener, err := net.Listen("tcp", address)
	if err == nil {
		if err := listener.Close(); err != nil {
			r.problem("Port", "%v", err)
			return
		}
		r.line("Port", "%s is free", address)
		return
	}
	if server.PortSet {
		url := serverURL(server.Host, server.Port)
		if continuaAnswers(ctx, url) {
			r.line("Port", "%s is in use by a Continua server: %s (it may use another data folder)", address, url)
			return
		}
		r.problem("Port", "%s is in use by another program, and PORT is set, so continua cannot start: %v", address, err)
		return
	}
	// A server that started without PORT took the first free port from the default (listen).
	var urls []string
	for port := config.DefaultPort; port <= config.DefaultPort+portFallbacks; port++ {
		if url := serverURL(server.Host, strconv.Itoa(port)); continuaAnswers(ctx, url) {
			urls = append(urls, url)
		}
	}
	switch len(urls) {
	case 0:
		r.line("Port", "%s is in use by another program: continua takes the next free port", address)
	case 1:
		r.line("Port", "%s is in use, so continua takes the next free port: a Continua server answers at %s "+
			"(it may use another data folder)", address, urls[0])
	default:
		r.line("Port", "%s is in use, so continua takes the next free port: Continua servers answer at %s "+
			"(each may use another data folder)", address, strings.Join(urls, ", "))
	}
}

// continuaAnswers reports whether a Continua server answers the health request at url.
func continuaAnswers(ctx context.Context, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/health", http.NoBody)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	var health struct {
		Status string `json:"status"`
	}
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&health) == nil && health.Status == "ok"
}

// byteSize formats n bytes in B, KB, MB, GB or TB, with one decimal from 1 KB.
func byteSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 3; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}
