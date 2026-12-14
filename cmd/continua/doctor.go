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

	"github.com/continua-ai/continua/db/schema"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// doctorTimeout bounds each check that waits on another process: the database
// connection and the health request.
const doctorTimeout = 5 * time.Second

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the version, the data, the port and the engine",
		Long: `Print the version, where the data is and its size, the schema versions, whether
the port is free or a Continua server answers on it, and whether the durable engine is
available. doctor changes nothing: it does not create the SQLite file and applies no
migration. It exits with status 1 when a check finds a problem that stops the server
from starting.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDoctor(cmd.Context(), cmd.OutOrStdout())
		},
	}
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
		doctorSQLite(ctx, r, cfg.Database.Path)
		r.line("Engine", "not available in this release: it needs Postgres (DATABASE_URL), "+
			"and every /v1/engine request answers 501 engine_unavailable")
	} else {
		doctorPostgres(ctx, r, cfg.Database)
		r.line("Engine", "available: DATABASE_URL is set")
	}
	doctorPort(ctx, r, &cfg.Server)
	if r.problems > 0 {
		return fmt.Errorf("doctor found %d problem(s)", r.problems)
	}
	return nil
}

func doctorSQLite(ctx context.Context, r *doctorReport, path string) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		r.line("Data", "%s (not created yet: continua creates it at the first start)", path)
		return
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
		return
	}
	versions, err := sqlite.SchemaVersions(ctx, path)
	switch platform := versions["platform"]; {
	case err != nil:
		r.problem("Schema", "%v", err)
	case platform > len(known):
		r.problem("Schema", "%s: this binary knows platform %d, so it cannot open the file: "+
			"run a newer continua", schemaLine(versions), len(known))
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
	for _, component := range []struct{ name, table string }{
		{name: "platform", table: "schema_migrations"},
		{name: "engine", table: "engine_schema_migrations"},
	} {
		var exists, dirty bool
		var version int64
		err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", component.table).Scan(&exists)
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
		default:
			r.line("Schema", "%s %d", component.name, version)
		}
	}
}

// doctorPort reports whether the server's port is free, and which server answers on it
// when it is not.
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
	url := serverURL(server.Host, server.Port)
	switch {
	case continuaAnswers(ctx, url):
		r.line("Port", "%s is in use by a Continua server: %s", address, url)
	case server.PortSet:
		r.problem("Port", "%s is in use by another program, and PORT is set, so continua cannot start: %v", address, err)
	default:
		r.line("Port", "%s is in use by another program: continua takes the next free port", address)
	}
}

// continuaAnswers reports whether a Continua server answers the health request at url.
func continuaAnswers(ctx context.Context, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, doctorTimeout)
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
