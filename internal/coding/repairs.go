package coding

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
)

// RepairState is how far a repair is.
type RepairState string

// The states. Nothing is changed in a skill unless it is RepairSaved.
const (
	RepairWorking   RepairState = "working"
	RepairReady     RepairState = "ready"
	RepairSaved     RepairState = "saved"
	RepairUndone    RepairState = "undone"
	RepairDiscarded RepairState = "discarded"
	RepairStopped   RepairState = "stopped"
	RepairFailed    RepairState = "failed"
)

// ErrRepairState reports that a repair is in another state than the user saw.
var ErrRepairState = errors.New("the repair is in another state")

// Repair is one run of the user's own agent that repairs skills.
type Repair struct {
	id int64
	// Kind is the fault that the user saw.
	Kind   string
	Skills []string
	Agent  agentlog.Agent
	State  RepairState
	// Says is what the agent said at the end, and Problem why it failed.
	Says, Problem string
	StartedAt     time.Time
	EndedAt       time.Time
	DecidedAt     time.Time
	// Files are the changed ones. Repairs leaves them out.
	Files []RepairFile
}

// RepairFile is a file that the agent changed in its copy.
type RepairFile struct {
	Skill string
	agentsetup.Replacement
	Saved bool
}

// ID is what the pages know it by.
func (r *Repair) ID() string { return repairID(r.id) }

const repairPrefix = "repair_"

func repairID(row int64) string { return repairPrefix + strconv.FormatInt(row, 10) }

func repairRow(id string) (int64, error) {
	row, err := strconv.ParseInt(strings.TrimPrefix(id, repairPrefix), 10, 64)
	if err != nil || !strings.HasPrefix(id, repairPrefix) {
		return 0, ErrNotFound
	}
	return row, nil
}

func repairOf(row *codingsqlite.Repair) (*Repair, error) {
	r := &Repair{
		id: row.ID, Kind: row.Kind, Agent: agentlog.Agent(row.Agent), State: RepairState(row.State), Says: deref(row.Says), Problem: deref(row.Problem),
		StartedAt: timeOf(row.StartedAt),
	}
	if row.EndedAt != nil {
		r.EndedAt = timeOf(*row.EndedAt)
	}
	if row.DecidedAt != nil {
		r.DecidedAt = timeOf(*row.DecidedAt)
	}
	if err := json.Unmarshal([]byte(row.Skills), &r.Skills); err != nil {
		return nil, fmt.Errorf("read a repair: %w", err)
	}
	return r, nil
}

// StartRepair stores a repair that works now, and returns its id.
func (db *DB) StartRepair(ctx context.Context, kind string, skills []string, agent agentlog.Agent) (id string, err error) {
	names, err := json.Marshal(skills)
	if err != nil {
		return "", err
	}
	err = db.inTx(ctx, func(q *codingsqlite.Queries) error {
		row, err := q.AddRepair(ctx, codingsqlite.AddRepairParams{Kind: kind, Skills: string(names), Agent: string(agent), StartedAt: time.Now().UnixMicro()})
		id = repairID(row)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("store a repair: %w", err)
	}
	return id, nil
}

// Repairs returns the repairs that work, wait or are saved, and the others since then, the last first.
func (db *DB) Repairs(ctx context.Context, since time.Time) ([]Repair, error) {
	rows, err := db.q.ListRepairs(ctx, since.UnixMicro())
	if err != nil {
		return nil, fmt.Errorf("read the repairs: %w", err)
	}
	repairs := make([]Repair, 0, len(rows))
	for i := range rows {
		r, err := repairOf(&rows[i])
		if err != nil {
			return nil, err
		}
		repairs = append(repairs, *r)
	}
	return repairs, nil
}

// Repair returns one with its files.
func (db *DB) Repair(ctx context.Context, id string) (*Repair, error) {
	return getRepair(ctx, db.q, id)
}

func getRepair(ctx context.Context, q *codingsqlite.Queries, id string) (*Repair, error) {
	number, err := repairRow(id)
	if err != nil {
		return nil, err
	}
	row, err := q.GetRepair(ctx, number)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("read a repair: %w", err)
	}
	r, err := repairOf(&row)
	if err != nil {
		return nil, err
	}
	files, err := q.ListRepairFiles(ctx, number)
	if err != nil {
		return nil, fmt.Errorf("read the files of a repair: %w", err)
	}
	for i := range files {
		file := &files[i]
		r.Files = append(r.Files, RepairFile{
			Skill: file.Skill, Saved: file.Saved == 1,
			Replacement: agentsetup.Replacement{File: file.File, Project: file.Project, Before: file.Before, After: &file.After},
		})
	}
	return r, nil
}

// EndRepair stores what became of the work: RepairReady with files, RepairFailed or RepairStopped. It changes
// nothing when the user stopped the repair before.
func (db *DB) EndRepair(ctx context.Context, id string, end *Repair) error {
	number, err := repairRow(id)
	if err != nil {
		return err
	}
	now := time.Now().UnixMicro()
	err = db.inTx(ctx, func(q *codingsqlite.Queries) error {
		n, err := q.EndRepair(ctx, codingsqlite.EndRepairParams{State: string(end.State), Says: orNull(end.Says), Problem: orNull(end.Problem), Now: &now, ID: number})
		if err != nil || n == 0 {
			return err
		}
		for i := range end.Files {
			file := &end.Files[i]
			if err := q.AddRepairFile(ctx, codingsqlite.AddRepairFileParams{
				Repair: number, Place: int64(i), Skill: file.Skill, File: file.File, Project: file.Project, Before: file.Before, After: *file.After,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store the end of a repair: %w", err)
	}
	return nil
}

// SaveRepair writes the files of these skills, or of all when skills is empty.
func (db *DB) SaveRepair(ctx context.Context, id string, skills []string) error {
	return db.decideRepair(ctx, id, RepairReady, RepairSaved, func(q *codingsqlite.Queries, r *Repair) error {
		var files []agentsetup.Replacement
		for i := range r.Files {
			file := &r.Files[i]
			if len(skills) > 0 && !slices.Contains(skills, file.Skill) {
				continue
			}
			files = append(files, file.Replacement)
			if err := q.SetRepairFileSaved(ctx, codingsqlite.SetRepairFileSavedParams{Saved: 1, Repair: r.id, Place: int64(i)}); err != nil {
				return err
			}
		}
		if len(files) == 0 {
			return ErrNotFound
		}
		return agentsetup.ReplaceAll(files)
	})
}

// UndoRepair writes the text that was there before.
func (db *DB) UndoRepair(ctx context.Context, id string) error {
	return db.decideRepair(ctx, id, RepairSaved, RepairUndone, func(q *codingsqlite.Queries, r *Repair) error {
		var files []agentsetup.Replacement
		for i := range r.Files {
			if r.Files[i].Saved {
				files = append(files, r.Files[i].Back())
			}
			if err := q.SetRepairFileSaved(ctx, codingsqlite.SetRepairFileSavedParams{Saved: 0, Repair: r.id, Place: int64(i)}); err != nil {
				return err
			}
		}
		return agentsetup.ReplaceAll(files)
	})
}

// DiscardRepair forgets the changes, which are in no skill.
func (db *DB) DiscardRepair(ctx context.Context, id string) error {
	return db.decideRepair(ctx, id, RepairReady, RepairDiscarded, func(q *codingsqlite.Queries, r *Repair) error {
		return q.DeleteRepairFiles(ctx, r.id)
	})
}

// StopRepair records that the user, or the end of the server, stopped the agent.
func (db *DB) StopRepair(ctx context.Context, id string) error {
	return db.decideRepair(ctx, id, RepairWorking, RepairStopped, func(*codingsqlite.Queries, *Repair) error { return nil })
}

// decideRepair goes from one state to the next. The files change in the transaction, during which no other process
// of Continua changes one. When it ends in between, the files say what is done, and the next try goes on from there.
func (db *DB) decideRepair(ctx context.Context, id string, from, to RepairState, do func(*codingsqlite.Queries, *Repair) error) error {
	ctx = context.WithoutCancel(ctx)
	return db.inTx(ctx, func(q *codingsqlite.Queries) error {
		r, err := getRepair(ctx, q, id)
		if err != nil {
			return err
		}
		if r.State != from {
			return fmt.Errorf("%w: it is %s", ErrRepairState, r.State)
		}
		if err := do(q, r); err != nil {
			return err
		}
		now := time.Now().UnixMicro()
		if err := q.DecideRepair(ctx, codingsqlite.DecideRepairParams{State: string(to), Now: &now, ID: r.id}); err != nil {
			return fmt.Errorf("store a repair: %w", err)
		}
		return nil
	})
}
