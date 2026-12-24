package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

func resetCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "reset",
		Short: "Delete the data files and everything in them (SQLite)",
		Long: `Delete the SQLite file $CONTINUA_HOME/continua.db, with every trace in it, and
coding.db next to it, with the sessions that Continua read of your coding agents and your
consent to read them. What you switched off in the setup of your agents stays off, and
Continua cannot bring it back after that. The WAL and shared-memory files go too, and the
results of the tests of your skills and of your instructions, and no other file: reset keeps the skill tests themselves, the empty lock files, and the agents' own histories. The next start creates an empty
continua.db. reset asks first; --yes deletes without asking, and is needed when stdin is
not a terminal. It refuses while a server or another program has one of the files open:
stop it first. A file that is not an SQLite database goes too.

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

// runReset deletes the SQLite files and their companions once the user confirms on in, a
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
	files := []dataFile{
		{path: cfg.Database.Path, holds: "every trace in it", after: " The next start creates an empty file."},
		{path: cfg.Database.CodingFile(), holds: "every session of your coding agents in it, with the way back for what you switched off in their setup"},
	}
	var found []dataFile
	for _, file := range files {
		if _, err := os.Stat(file.path); !errors.Is(err, fs.ErrNotExist) {
			found = append(found, file)
		}
	}
	tests, err := skillsuite.HoldAll(filepath.Dir(cfg.Database.Path))
	if err != nil {
		return err
	}
	defer tests.Release()
	if len(found) == 0 && !tests.HasLeftovers() {
		fmt.Fprintf(out, "Nothing to reset: %s does not exist.\n", cfg.Database.Path)
		return nil
	}
	// Before the check below: InUse can move a WAL that a crash left into the file.
	if !yes && !terminal {
		return errors.New("reset asks before it deletes, and stdin is not a terminal: " +
			"run continua reset --yes to delete without asking")
	}
	for _, file := range found {
		inUse, err := sqlite.InUse(ctx, file.path)
		if err != nil {
			return err
		}
		if inUse {
			return errInUse(file.path)
		}
	}

	if !yes {
		confirmed, err := confirmReset(in, out, found, tests.HasLeftovers())
		if err != nil {
			return err
		}
		if !confirmed {
			fmt.Fprintln(out, "Nothing deleted.")
			return nil
		}
	}

	for _, file := range found {
		if err := sqlite.Delete(ctx, file.path); err != nil {
			if errors.Is(err, sqlite.ErrInUse) {
				return errInUse(file.path)
			}
			return err
		}
		fmt.Fprintf(out, "Deleted %s.%s\n", file.path, file.after)
	}
	if err := os.RemoveAll(filepath.Join(filepath.Dir(cfg.Database.CodingFile()), coding.RepairsFolder)); err != nil {
		return err
	}
	if err := tests.Forget(); err != nil {
		return err
	}
	if tests.HasLeftovers() {
		fmt.Fprintln(out, "Deleted the results of your tests. The skill tests themselves stay.")
	}
	return nil
}

// dataFile is one file that reset deletes.
type dataFile struct {
	path string
	// holds says what goes with the file, and after what comes once it is gone.
	holds, after string
}

// confirmReset asks on out whether to delete the files, and reads the answer from in.
func confirmReset(in io.Reader, out io.Writer, files []dataFile, hasResults bool) (bool, error) {
	questions := make([]string, 0, len(files)+1)
	for _, file := range files {
		size, wal, err := sqlite.Sizes(file.path)
		if err != nil {
			return false, err
		}
		questions = append(questions, fmt.Sprintf("%s (%s) and %s", file.path, byteSize(size+wal), file.holds))
	}
	if hasResults {
		questions = append(questions, "the results of the tests of your skills and instructions")
	}
	fmt.Fprintf(out, "Delete %s? This cannot be undone. [y/N] ", strings.Join(questions, ", and "))
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}

func errInUse(path string) error {
	return fmt.Errorf("a server or another program has %s open: stop it, then run continua reset again", path)
}
