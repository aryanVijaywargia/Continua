// Package coding owns the file of the coding agents section, $CONTINUA_HOME/coding.db: what
// Continua has read of the session histories of the user's coding agents.
//
// The file is apart from the platform's (internal/store/sqlite), so no search, assistant,
// MCP tool or export of the platform can reach the private text in it. It exists only while
// the user lets Continua read the histories: Service.Consent creates it and Service.DeleteAll
// deletes it, and the consent with it.
//
// Private text is masked and cut before it is stored (text.go), and is in four tables only,
// texts, commands, command_uses (names of programs) and repositories. With the setting hide_text on, none is stored.
// setup_changes and repair_files have text of the user's own files instead: what Continua changed in them, or offers
// to change, as it was before and after, so that the user can compare and undo it. hide_text leaves these, and takes
// the words of the agent about it (repairs.says), which are masked like other text.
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
	"maps"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	codingschema "github.com/continua-ai/continua/db/schema/coding"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// SchemaComponent names the tables of this package in schema_versions.
const SchemaComponent = "coding"

// idleSearch is how long the connections of the search stay open without one: they hold memory.
const idleSearch = time.Minute

// DB is the open file.
type DB struct {
	path string
	file *sqlite.File
	// q runs the reads on the read pool, and writeQ holds each query prepared on the write
	// connection.
	q, writeQ *codingsqlite.Queries
	// searchDB is the pool for the search of findings and habits. It takes all connections of a pool
	// for a while, and no page should wait for that. It is nil for a file that is open for reads only.
	searchDB *sql.DB
	found    *foundCache
	sessions *sessionsCache
	// only is the project whose findings and habits are looked for, or "" for all.
	only    string
	folders *folders
	// quick is true for what Quick returned.
	quick      bool
	background *background
	// toJoin is set when joinCopies failed.
	toJoin *atomic.Bool
}

// Open opens the file at path, and creates it when it does not exist. It finishes a removal
// of text that a crash interrupted.
func Open(ctx context.Context, path string) (*DB, error) {
	db := &DB{path: path, found: &foundCache{}, sessions: &sessionsCache{}, folders: &folders{}, background: newBackground(), toJoin: &atomic.Bool{}}
	file, err := sqlite.OpenFile(ctx, path, sqlite.Component{
		Name:       SchemaComponent,
		Migrations: codingschema.Migrations,
		MapReads:   true,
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
	if db.searchDB, err = file.MoreReads(); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	db.searchDB.SetConnMaxIdleTime(idleSearch)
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
	allowed, err := db.Permission(ctx)
	if err == nil && allowed.none() {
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

// StoredBefore reads the settings of a file that OpenReadOnly does not open without a consent, and
// whether it has sessions, from the time when there was one. Without a file it returns the defaults.
func StoredBefore(ctx context.Context, path string) (settings Settings, sessions bool, err error) {
	db, err := openReadOnly(ctx, path)
	if errors.Is(err, ErrNoConsent) {
		return DefaultSettings, false, nil
	}
	if err != nil {
		return Settings{}, false, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if settings, err = db.Settings(ctx); err != nil {
		return settings, false, err
	}
	count, err := db.q.CountSessions(ctx)
	return settings, count > 0, err
}

func openReadOnly(ctx context.Context, path string, setup ...string) (*DB, error) {
	file, err := sqlite.OpenFileReadOnly(ctx, path, sqlite.Component{Name: SchemaComponent, Migrations: codingschema.Migrations, MapReads: true}, setup...)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoConsent
	}
	if err != nil {
		return nil, err
	}
	return &DB{path: path, file: file, q: codingsqlite.New(file.ReadDB()), found: &foundCache{}, sessions: &sessionsCache{}, folders: &folders{}, background: newBackground(), toJoin: &atomic.Bool{}}, nil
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

// Only makes the findings and the habits those of one project, and those of the whole setup. It is
// for a DB that answers about no other project: looking for all of them takes longer.
func (db *DB) Only(project string) { db.only = project }

// Close closes the file.
func (db *DB) Close() error {
	db.background.close()
	var err error
	if db.searchDB != nil {
		err = db.searchDB.Close()
	}
	return errors.Join(err, db.file.Close())
}

// write runs fn in one write transaction. Nobody gets what was found before it.
func (db *DB) write(ctx context.Context, fn func(*codingsqlite.Queries) error) error {
	defer db.found.drop()
	return db.inTx(ctx, fn)
}

// add is write for what an agent did: what was found before it stays good enough to look at.
func (db *DB) add(ctx context.Context, fn func(*codingsqlite.Queries) error) error {
	defer db.found.outdate()
	return db.inTx(ctx, fn)
}

// inTx is write for what changes nothing that was found.
func (db *DB) inTx(ctx context.Context, fn func(*codingsqlite.Queries) error) error {
	if db.writeQ == nil {
		return sqlite.ErrReadOnly
	}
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
	return settingsOf(&row), nil
}

func settingsOf(row *codingsqlite.Setting) Settings {
	return Settings{HideText: row.HideText == 1, KeepTextDays: int(row.KeepTextDays)}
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

// Permission says which sessions the user lets Continua read.
type Permission struct {
	// Agents has those of which it may read every session.
	Agents []agentlog.Agent
	// Projects has the ids of the projects of which it may read the sessions of an agent.
	Projects map[agentlog.Agent][]string
}

func (p *Permission) none() bool { return len(p.Agents) == 0 && len(p.Projects) == 0 }

// Covers reports whether it may read the sessions of this agent in a project.
func (p *Permission) Covers(agent agentlog.Agent, project string) bool {
	return slices.Contains(p.Agents, agent) || slices.Contains(p.Projects[agent], project)
}

// Permission reads what the user allowed.
func (db *DB) Permission(ctx context.Context) (*Permission, error) {
	agents, err := db.Consents(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListProjectConsents(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the consents for projects: %w", err)
	}
	permission := &Permission{Agents: agents, Projects: map[agentlog.Agent][]string{}}
	for _, row := range rows {
		agent := agentlog.Agent(row.Agent)
		permission.Projects[agent] = append(permission.Projects[agent], row.Project)
	}
	return permission, nil
}

// MayRead reports whether the user lets Continua read the sessions of any agent in a project, which
// ProjectFolder returned.
func (db *DB) MayRead(ctx context.Context, project string) (bool, error) {
	return db.MayTell(ctx, repositoryID(db.folders.named(project)))
}

// MayReadOf is MayRead for the sessions of one agent.
func (db *DB) MayReadOf(ctx context.Context, agent agentlog.Agent, project string) (bool, error) {
	permission, err := db.Permission(ctx)
	if err != nil {
		return false, err
	}
	return permission.Covers(agent, repositoryID(db.folders.named(project))), nil
}

// MayTell is MayRead for the id of a project. What was read stays stored after the user took the
// permission back, but an agent gets nothing of it. Of joined projects it needs the permission for
// each. Two copies that Continua joined itself are only one project while it is the same for both.
func (db *DB) MayTell(ctx context.Context, id string) (bool, error) {
	permission, err := db.Permission(ctx)
	if err != nil {
		return false, err
	}
	ids, err := db.group(ctx, id)
	if err != nil {
		return false, err
	}
	return len(permission.Agents) > 0 || !slices.ContainsFunc(ids, func(id string) bool {
		return !slices.ContainsFunc(slices.Collect(maps.Values(permission.Projects)), func(projects []string) bool { return slices.Contains(projects, id) })
	}), nil
}

// allowProject records that the user lets Continua read the sessions of these agents in a project,
// beside what it may read already. It is the project that the user was asked about: it is not
// looked up here, because its folder can be a part of another one by now. It counts for the folders
// that the user joined with it, and not for a copy that Continua joined itself.
func (db *DB) allowProject(ctx context.Context, agents []agentlog.Agent, project string, now int64) error {
	if project == "" {
		return ErrNoProject
	}
	ids, err := db.joinedByUser(ctx, repositoryID(db.folders.named(project)))
	if err != nil {
		return err
	}
	err = db.write(ctx, func(q *codingsqlite.Queries) error {
		for _, agent := range agents {
			for _, id := range ids {
				err := q.AddProjectConsent(ctx, codingsqlite.AddProjectConsentParams{Agent: string(agent), Project: id, GivenAt: now})
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store the consent for a project: %w", err)
	}
	return db.joinCopies(ctx)
}

// forbidProject takes back the permission for one project, and fails with ErrNotFound when there is
// none. What was read of it stays.
func (db *DB) forbidProject(ctx context.Context, id string) error {
	ids, err := db.group(ctx, id)
	if err != nil {
		return err
	}
	removed := int64(0)
	err = db.write(ctx, func(q *codingsqlite.Queries) error {
		for _, id := range ids {
			rows, err := q.DeleteProjectConsent(ctx, id)
			if err != nil {
				return err
			}
			removed += rows
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("take back the consent for a project: %w", err)
	}
	if removed == 0 {
		return ErrNotFound
	}
	return db.joinCopies(ctx)
}

// forbidAll takes back all that the user allowed.
func (db *DB) forbidAll(ctx context.Context) error {
	if err := db.write(ctx, func(q *codingsqlite.Queries) error {
		return errors.Join(q.DeleteConsents(ctx), q.DeleteProjectConsents(ctx))
	}); err != nil {
		return err
	}
	return db.joinCopies(ctx)
}

// setConsents records that the user lets Continua read all sessions of these agents and of no
// others. A permission for one project stays for the others. It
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
		if err := q.DeleteNeedlessConsents(ctx); err != nil {
			return err
		}
		return changeSettings(ctx, q, change)
	})
	if err != nil {
		return fmt.Errorf("store the consent: %w", err)
	}
	return errors.Join(db.joinCopies(ctx), db.finishRemoval(ctx))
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
	return errors.Join(q.HideTexts(ctx), q.HideCommands(ctx), q.HideSummaries(ctx), q.HideRepositories(ctx), q.HideNewFiles(ctx), q.HideRepairs(ctx), q.NoteRemoval(ctx))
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
	return db.file.Rebuild(ctx, func(tx *sql.Tx) error { return db.writeQ.WithTx(tx).NoteRebuild(ctx) })
}

func flag(set bool) int64 {
	if set {
		return 1
	}
	return 0
}
