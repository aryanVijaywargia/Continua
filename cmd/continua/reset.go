package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

func resetCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "reset",
		Short: "Delete the data file and every trace in it (SQLite)",
		Long: `Delete the SQLite file $CONTINUA_HOME/continua.db, with every trace in it, and its
WAL and shared-memory files, and no other file: it keeps the empty write-lock file. The
next start creates an empty file. reset asks first; --yes deletes without asking, and is
needed when stdin is not a terminal. It refuses while a server or another program has
the file open: stop it first. A file that is not an SQLite database goes too.

With DATABASE_URL reset refuses: it does not delete a Postgres database.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			in := cmd.InOrStdin()
			return runReset(cmd.Context(), in, isTerminal(in), cmd.OutOrStdout(), yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "delete without asking")
	return cmd
}

// isTerminal reports whether in is a terminal, where a person can answer reset's
// question. Another character device, such as the null device, is not one.
func isTerminal(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// runReset deletes the SQLite file and its companions once the user confirms on in, a
// terminal, or with yes set. Any answer but y or yes deletes nothing.
func runReset(ctx context.Context, in io.Reader, terminal bool, out io.Writer, yes bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.Database.URL != "" {
		return errors.New("reset deletes the SQLite file, and DATABASE_URL is set: continua does not " +
			"delete a Postgres database. Unset DATABASE_URL to reset the file in CONTINUA_HOME")
	}
	path := cfg.Database.Path
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(out, "Nothing to reset: %s does not exist.\n", path)
		return nil
	}
	// Before the check below: InUse can move a WAL that a crash left into the file.
	if !yes && !terminal {
		return errors.New("reset asks before it deletes, and stdin is not a terminal: " +
			"run continua reset --yes to delete without asking")
	}
	inUse, err := sqlite.InUse(ctx, path)
	if err != nil {
		return err
	}
	if inUse {
		return errInUse(path)
	}

	if !yes {
		file, wal, err := sqlite.Sizes(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Delete %s (%s) and every trace in it? This cannot be undone. [y/N] ",
			path, byteSize(file+wal))
		answer, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
			fmt.Fprintln(out, "Nothing deleted.")
			return nil
		}
	}

	if err := sqlite.Delete(ctx, path); err != nil {
		if errors.Is(err, sqlite.ErrInUse) {
			return errInUse(path)
		}
		return err
	}
	fmt.Fprintf(out, "Deleted %s. The next start creates an empty file.\n", path)
	return nil
}

func errInUse(path string) error {
	return fmt.Errorf("a server or another program has %s open: stop it, then run continua reset again", path)
}
