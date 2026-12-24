package coding

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
)

// SetupState is what the user did with something in the setup of their agents.
type SetupState string

// The states. SetupBack is for something that is on again.
const (
	SetupOff  SetupState = "off"
	SetupKept SetupState = "kept"
	SetupBack SetupState = "back"
)

// KindRule is the kind of a rule in an instruction file, and KindPlugin that of a plugin of Claude
// Code. The other kinds are those of extensions.
const (
	KindRule   = "rule"
	KindPlugin = "plugin"
	// KindAdvice is for what Continua wrote into an instruction file. SetupOff is then for one that is there.
	KindAdvice = "advice"
)

// SetupChange is a skill, an MCP server or a rule that the user switched off here, or keeps.
type SetupChange struct {
	id int64
	// Item is the id of what changed, and Kind an ExtensionKind, KindRule or KindPlugin.
	Item  string
	Agent agentlog.Agent
	Kind  string
	Name  string
	// Project is the folder of the project that has it, or "" for the whole setup.
	Project string
	// Subject is the id of the habit that it answers, or "". An advice can answer several findings and habits,
	// with a space between their ids.
	Subject string
	State   SetupState
	// Edit is what was done, or nil when there is nothing to undo.
	Edit     *agentsetup.Edit
	At       time.Time
	UndoneAt time.Time
}

// ID is what BringBack knows it by.
func (c *SetupChange) ID() string { return setupChangeID(c.id) }

func setupChangeID(row int64) string { return "change_" + strconv.FormatInt(row, 10) }

// RepositoryIn is the project in this folder, also when no session of it is stored any more.
func RepositoryIn(folder string) Repository {
	return Repository{ID: repositoryID(folder), Name: filepath.Base(folder), Path: folder}
}

// SetupProjects returns the projects of which Continua may read the setup: those with a session
// that the user lets it read, and whose folder is on this machine.
func (db *DB) SetupProjects(ctx context.Context) ([]Repository, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	var projects []Repository
	seen := map[string]bool{}
	for i := range all {
		project := all[i].Repository
		if seen[project.ID] || project.Path == "" {
			continue
		}
		seen[project.ID] = true
		if info, err := os.Stat(project.Path); err != nil || !info.IsDir() {
			continue
		}
		allowed, err := db.MayTell(ctx, project.ID)
		if err != nil {
			return nil, err
		}
		if allowed {
			projects = append(projects, project)
		}
	}
	return projects, nil
}

// SetupChanges returns what the user did with their setup here, the last first.
func (db *DB) SetupChanges(ctx context.Context) ([]SetupChange, error) {
	return setupChanges(ctx, db.q)
}

func setupChanges(ctx context.Context, q *codingsqlite.Queries) ([]SetupChange, error) {
	rows, err := q.ListSetupChanges(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the changes of the setup: %w", err)
	}
	changes := make([]SetupChange, len(rows))
	for i := range rows {
		row := &rows[i]
		changes[i] = SetupChange{
			id: row.ID, Item: row.Item, Agent: agentlog.Agent(row.Agent), Kind: row.Kind, Name: row.Name, Project: row.Project,
			Subject: row.Subject, State: SetupState(row.State), At: timeOf(row.At),
		}
		if row.UndoneAt != nil {
			changes[i].UndoneAt = timeOf(*row.UndoneAt)
		}
		if row.Edit != nil {
			if err := json.Unmarshal([]byte(*row.Edit), &changes[i].Edit); err != nil {
				return nil, fmt.Errorf("read a change of the setup: %w", err)
			}
		}
	}
	return changes, nil
}

// SwitchOff makes the change in the file of the agent and keeps how to undo it. It returns the id of
// the change.
func (db *DB) SwitchOff(ctx context.Context, change *SetupChange) (id string, err error) {
	ctx = context.WithoutCancel(ctx) // The file and the row go together.
	if err := change.Edit.Try(); err != nil {
		return "", err
	}
	// The way back is stored first: a file that Continua changed is never without it.
	var row int64
	err = db.inTx(ctx, func(q *codingsqlite.Queries) (err error) {
		row, err = addSetupChange(ctx, q, change, SetupOff)
		return err
	})
	if err != nil {
		return "", err
	}
	// No other process changes a file of the setup during this transaction.
	var applyErr error
	err = db.inTx(ctx, func(q *codingsqlite.Queries) error {
		if applyErr = change.Edit.Apply(); applyErr != nil {
			if change.Edit.IsHalfDone() {
				return setSetupEdit(ctx, q, row, change.Edit)
			}
			return q.DeleteSetupChange(ctx, row)
		}
		// Something else in the file can be different since.
		if err := setSetupEdit(ctx, q, row, change.Edit); err != nil {
			return err
		}
		return endBefore(ctx, q, change, row)
	})
	if err := errors.Join(applyErr, err); err != nil {
		return "", err
	}
	return setupChangeID(row), db.answerHabit(ctx, change.Subject, DecisionApplied)
}

// KeepSetup remembers that the user wants to keep it. It returns the id of the change.
func (db *DB) KeepSetup(ctx context.Context, change *SetupChange) (id string, err error) {
	kept := *change
	kept.Edit = nil
	err = db.inTx(ctx, func(q *codingsqlite.Queries) error {
		row, err := addSetupChange(ctx, q, &kept, SetupKept)
		if err != nil {
			return err
		}
		id = setupChangeID(row)
		return endBefore(ctx, q, change, row)
	})
	return id, err
}

// endBefore ends the changes of the same item before this one. The same rule can be there more than
// one time, and each one that is off keeps its own way back.
func endBefore(ctx context.Context, q *codingsqlite.Queries, change *SetupChange, row int64) error {
	if change.Kind == KindRule {
		return nil
	}
	now := time.Now().UnixMicro()
	return q.EndSetupChanges(ctx, codingsqlite.EndSetupChangesParams{Now: &now, Item: change.Item, Before: row})
}

func addSetupChange(ctx context.Context, q *codingsqlite.Queries, change *SetupChange, state SetupState) (int64, error) {
	row := codingsqlite.AddSetupChangeParams{
		Item: change.Item, Agent: string(change.Agent), Kind: change.Kind, Name: change.Name, Project: change.Project,
		Subject: change.Subject, State: string(state), At: time.Now().UnixMicro(),
	}
	if change.Edit != nil {
		data, err := json.Marshal(change.Edit)
		if err != nil {
			return 0, err
		}
		edit := string(data)
		row.Edit = &edit
	}
	id, err := q.AddSetupChange(ctx, row)
	if err != nil {
		return 0, fmt.Errorf("store a change of the setup: %w", err)
	}
	return id, nil
}

func setSetupEdit(ctx context.Context, q *codingsqlite.Queries, row int64, edit *agentsetup.Edit) error {
	data, err := json.Marshal(edit)
	if err != nil {
		return err
	}
	text := string(data)
	if err := q.SetSetupEdit(ctx, codingsqlite.SetSetupEditParams{Edit: &text, ID: row}); err != nil {
		return fmt.Errorf("store a change of the setup: %w", err)
	}
	return nil
}

// BringBack undoes what SwitchOff or KeepSetup did, by the id of the change. It does not matter in
// which order the changes of a file come back.
func (db *DB) BringBack(ctx context.Context, id string) error {
	ctx = context.WithoutCancel(ctx)
	var change *SetupChange
	err := db.inTx(ctx, func(q *codingsqlite.Queries) error {
		changes, err := setupChanges(ctx, q)
		if err != nil {
			return err
		}
		slices.SortFunc(changes, func(a, b SetupChange) int { return cmp.Compare(a.id, b.id) })
		at := slices.IndexFunc(changes, func(c SetupChange) bool { return c.ID() == id && c.State != SetupBack })
		if at < 0 {
			return ErrNotFound
		}
		change = &changes[at]
		if change.Edit != nil {
			var later []*SetupChange
			var edits []*agentsetup.Edit
			for i := at + 1; i < len(changes); i++ {
				if c := &changes[i]; c.Edit != nil && c.Edit.File == change.Edit.File {
					later, edits = append(later, c), append(edits, c.Edit)
				}
			}
			if err := change.Edit.Undo(edits...); err != nil {
				return err
			}
			for _, c := range later {
				if err := setSetupEdit(ctx, q, c.id, c.Edit); err != nil {
					return err
				}
			}
		}
		now := time.Now().UnixMicro()
		if err := q.EndSetupChange(ctx, codingsqlite.EndSetupChangeParams{Now: &now, ID: change.id}); err != nil {
			return fmt.Errorf("store a change of the setup: %w", err)
		}
		return nil
	})
	if err != nil || change.State != SetupOff {
		return err
	}
	return db.answerHabit(ctx, change.Subject, DecisionOpen)
}

// answerHabit records the answer to what the change is about, so that it is no suggestion while the change is
// made.
func (db *DB) answerHabit(ctx context.Context, subject string, state DecisionState) error {
	var errs []error
	for _, id := range strings.Fields(subject) {
		if err := db.Decide(ctx, []string{id}, &Decision{State: state}); !errors.Is(err, ErrNotFound) { // Else its sessions were deleted.
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
