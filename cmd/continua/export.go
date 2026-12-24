package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

func exportCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "export <trace>",
		Short: "Write one trace to its own SQLite file (SQLite)",
		Long: `Write one trace, with its spans, their payloads and events, its session and its
project, to a new SQLite file in Continua's schema. <trace> is the trace's id, which the
console shows in the trace's URL, or its trace_id. The file is <trace>.continua.db in the
current directory unless -o names another path; export does not overwrite a file.

To open the trace, put the file in an empty directory as continua.db and start continua
with CONTINUA_HOME set to that directory. export only reads the data file, in one
transaction, so the server may keep running. (After a server was killed, SQLite first moves
what it left in the -wal file into the data file.) After an update of continua, start it once
before you export: only the server applies the migrations. Ctrl-C stops export, and export then
deletes the file that it began.

With DATABASE_URL export refuses: it reads the SQLite store only.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// ExportTrace deletes its unfinished file when ctx ends.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runExport(ctx, cmd.OutOrStdout(), args[0], output)
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "the file to write (default <trace>.continua.db)")
	return cmd
}

func runExport(ctx context.Context, out io.Writer, ref, output string) (err error) {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.Database.URL != "" {
		return errors.New("export reads the SQLite store, and DATABASE_URL is set: " +
			"unset DATABASE_URL to export a trace from the file in CONTINUA_HOME")
	}
	if _, err := os.Stat(cfg.Database.Path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s does not exist: there is no trace to export", cfg.Database.Path)
	}
	if output == "" {
		output = exportFileName(ref)
	}

	s, err := sqlite.OpenReadOnly(ctx, cfg.Database.Path)
	if errors.Is(err, sqlite.ErrSchemaTooOld) {
		return fmt.Errorf("start continua once to update the file: %w", err)
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	export, err := s.ExportTrace(ctx, ref, output)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Wrote trace %s, with %d spans and %d events, to %s.\n",
		export.TraceID, export.Spans, export.Events, output)
	fmt.Fprintf(out, "To open it, copy it to an empty directory as continua.db and start continua "+
		"with CONTINUA_HOME set to that directory.\n")
	return nil
}

// exportFileName returns <ref>.continua.db, with every character of ref that is not a
// letter, a digit, '-', '_' or '.' replaced by '_': a trace_id may hold a '/'.
func exportFileName(ref string) string {
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '_'
	}, ref)
	return safe + ".continua.db"
}
