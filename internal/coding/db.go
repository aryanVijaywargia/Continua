// Package coding owns the file of the coding agents section, $CONTINUA_HOME/coding.db: what
// Continua has read of the session histories of the user's coding agents.
//
// The file is apart from the platform's (internal/store/sqlite), so no search, assistant,
// MCP tool or export of the platform can reach the private text in it. It exists only while
// the user lets Continua read the histories: Service.Consent creates it and Service.DeleteAll
// deletes it, and the consent with it.
//
// Private text is masked and cut before it is stored (text.go), and is in three tables only,
// texts, commands and repositories. With the setting hide_text on, none is stored.
//
// A session that continues another one starts with a copy of its messages. Each message
// counts in one session (owner.go), and the totals of a session are computed from its steps
// after each change, never added up.
package coding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	codingschema "github.com/continua-ai/continua/db/schema/coding"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// SchemaComponent names the tables of this package in schema_versions.
const SchemaComponent = "coding"

// DB is the open file.
type DB struct {
	path string
	file *sqlite.File
	// q runs the reads on the read pool, and writeQ holds each query prepared on the write
	// connection.
	q, writeQ *codingsqlite.Queries
	found     foundCache
	folders   folders
}

// Open opens the file at path, and creates it when it does not exist. It finishes a removal
// of text that a crash interrupted.
func Open(ctx context.Context, path string) (*DB, error) {
	db := &DB{path: path}
	file, err := sqlite.OpenFile(ctx, path, sqlite.Component{
		Name:       SchemaComponent,
		Migrations: codingschema.Migrations,
		Prepare: func(ctx context.Context, write *sql.DB) (io.Closer, error) {
			var err error
			db.writeQ, err = codingsqlite.Prepare(ctx, write)
			return db.writeQ, err
		},
	})
	if err != nil {
		return nil, err
	}
	db.file, db.q = file, codingsqlite.New(file.ReadDB())
	if err := errors.Join(db.nameMachine(ctx), db.finishRemoval(ctx)); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

// OpenReadOnly opens the file for reads, also while a server has it open. It changes nothing, and
// fails with ErrNoConsent when there is no file, or when the user lets Continua read no agent.
// Each write on it fails. It does not have the text that is too old, and that of a session that
// goes on in another project.
func OpenReadOnly(ctx context.Context, path string) (*DB, error) {
	db, err := openReadOnly(ctx, path)
	if err != nil {
		return nil, err
	}
	agents, err := db.Consents(ctx)
	if err == nil && len(agents) == 0 {
		err = ErrNoConsent
	}
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	hide, err := db.hiding(ctx, time.Now())
	if err == nil && hide == nil {
		return db, nil
	}
	if err := errors.Join(err, db.Close()); err != nil {
		return nil, err
	}
	return openReadOnly(ctx, path, hide...)
}

func openReadOnly(ctx context.Context, path string, setup ...string) (*DB, error) {
	file, err := sqlite.OpenFileReadOnly(ctx, path, sqlite.Component{Name: SchemaComponent, Migrations: codingschema.Migrations}, setup...)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoConsent
	}
	if err != nil {
		return nil, err
	}
	return &DB{path: path, file: file, q: codingsqlite.New(file.ReadDB())}, nil
}

// nameMachine gives the machine that Continua runs on the name of its host.
func (db *DB) nameMachine(ctx context.Context) error {
	named, err := db.q.HereHasName(ctx)
	if err != nil {
		return fmt.Errorf("read the name of this machine: %w", err)
	}
	if named != 0 {
		return nil
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "this machine"
	}
	return db.write(ctx, func(q *codingsqlite.Queries) error { return q.NameMachine(ctx, strings.TrimSuffix(host, ".local")) })
}

// Close closes the file.
func (db *DB) Close() error { return db.file.Close() }

// write runs fn in one write transaction.
func (db *DB) write(ctx context.Context, fn func(*codingsqlite.Queries) error) error {
	if db.writeQ == nil {
		return sqlite.ErrReadOnly
	}
	defer db.found.drop()
	return db.file.WithSQLTx(ctx, func(tx *sql.Tx) error { return fn(db.writeQ.WithTx(tx)) })
}

// Settings are the privacy settings of the section.
type Settings struct {
	HideText bool
	// KeepTextDays is 0 to keep the text for ever.
	KeepTextDays int
}

// DefaultSettings are the settings of a new file.
var DefaultSettings = Settings{KeepTextDays: 90}

// SettingsChange has the settings to change; a nil field stays as it is.
type SettingsChange struct {
	HideText     *bool
	KeepTextDays *int
}

// Settings reads the settings.
func (db *DB) Settings(ctx context.Context) (Settings, error) {
	row, err := db.q.GetSettings(ctx)
	if err != nil {
		return Settings{}, fmt.Errorf("read the settings: %w", err)
	}
	return Settings{HideText: row.HideText == 1, KeepTextDays: int(row.KeepTextDays)}, nil
}

// Consents reads which agents the user lets Continua read.
func (db *DB) Consents(ctx context.Context) ([]agentlog.Agent, error) {
	rows, err := db.q.ListConsents(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the consents: %w", err)
	}
	agents := make([]agentlog.Agent, len(rows))
	for i, row := range rows {
		agents[i] = agentlog.Agent(row.Agent)
	}
	return agents, nil
}

// setConsents records that the user lets Continua read these agents and no others, and
// changes the settings in the same transaction, before anything is read.
func (db *DB) setConsents(ctx context.Context, agents []agentlog.Agent, change SettingsChange, now int64) error {
	err := db.write(ctx, func(q *codingsqlite.Queries) error {
		if err := q.DeleteConsents(ctx); err != nil {
			return err
		}
		for _, agent := range agents {
			if err := q.AddConsent(ctx, codingsqlite.AddConsentParams{Agent: string(agent), GivenAt: now}); err != nil {
				return err
			}
		}
		return changeSettings(ctx, q, change)
	})
	if err != nil {
		return fmt.Errorf("store the consent: %w", err)
	}
	return db.finishRemoval(ctx)
}

// ChangeSettings changes the settings. Turning HideText on removes the stored text, also from
// the free pages of the file and from its WAL, and that cannot be undone. So does a shorter
// KeepTextDays for the older text. Turning it off makes
// the reader read again every file that is still there. No import may run meanwhile.
func (db *DB) ChangeSettings(ctx context.Context, change SettingsChange) error {
	if err := db.write(ctx, func(q *codingsqlite.Queries) error { return changeSettings(ctx, q, change) }); err != nil {
		return fmt.Errorf("change the settings: %w", err)
	}
	return db.finishRemoval(ctx)
}

func changeSettings(ctx context.Context, q *codingsqlite.Queries, change SettingsChange) error {
	if change.KeepTextDays != nil {
		if err := q.SetKeepTextDays(ctx, int64(*change.KeepTextDays)); err != nil {
			return err
		}
		if err := expireText(ctx, q, time.Now()); err != nil {
			return err
		}
	}
	if change.HideText == nil {
		return nil
	}
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return err
	}
	if *change.HideText == (settings.HideText == 1) {
		return nil
	}
	if err := q.SetHideText(ctx, flag(*change.HideText)); err != nil {
		return err
	}
	if !*change.HideText {
		return q.ReadAllAgain(ctx)
	}
	// The rebuild cannot be part of this transaction. The flag makes Open do it after a crash.
	return errors.Join(q.HideTexts(ctx), q.HideCommands(ctx), q.HideRepositories(ctx), q.SetRebuildNeeded(ctx, 1))
}

// finishRemoval rebuilds the file when text was removed from its tables, whose bytes are
// still in the file. A request that ends does not stop it. After a failure the next change of
// the settings and the next Open try again.
func (db *DB) finishRemoval(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	settings, err := db.q.GetSettings(ctx)
	if err != nil {
		return fmt.Errorf("read the settings: %w", err)
	}
	if settings.RebuildNeeded == 0 {
		return nil
	}
	return db.file.Rebuild(ctx, func(tx *sql.Tx) error { return db.writeQ.WithTx(tx).SetRebuildNeeded(ctx, 0) })
}

func flag(set bool) int64 {
	if set {
		return 1
	}
	return 0
}
