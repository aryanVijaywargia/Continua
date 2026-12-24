package coding

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

// KindNewSkill is the kind of the repair in which an agent writes a skill for work that came back.
const KindNewSkill = "new_skill"

// KindCompareRules is the kind of the repair in which an agent says which rules of two files do not fit together. It
// has that in its Line, and is ready as long as nobody asks again.
const KindCompareRules = "compare_rules"

const compareSubject = "rules:"

// CompareSubject is the Subject of that work in a project.
func CompareSubject(project string) string { return compareSubject + project }

// ComparedProject is the project of such a Subject.
func ComparedProject(subject string) string { return strings.TrimPrefix(subject, compareSubject) }

// ErrRepairState reports that a repair is in another state than the user saw.
var ErrRepairState = errors.New("the repair is in another state")

// Repair is one run of the user's own agent that repairs skills, or writes a line for the instructions of a project.
type Repair struct {
	id int64
	// Kind is the fault that the user saw.
	Kind   string
	Skills []string
	// Subject is the id of the finding or the habit that asks for a line or a new skill. Line is what the agent wrote,
	// and no file: the change of the instructions is an advice of the setup.
	Subject, Line string
	Agent         agentlog.Agent
	State         RepairState
	// Says is what the agent said at the end, and Problem why it failed.
	Says, Problem string
	// Quote is what the program of the agent said about the Problem.
	Quote     string
	StartedAt time.Time
	EndedAt   time.Time
	DecidedAt time.Time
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
		id: row.ID, Kind: row.Kind, Agent: agentlog.Agent(row.Agent), State: RepairState(row.State), Says: deref(row.Says), Problem: deref(row.Problem), Quote: deref(row.Quote),
		Subject: deref(row.Subject), Line: deref(row.Line),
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

// WrittenLines returns the lines that agents wrote and the user did not discard, by the id of what asks for each.
func (db *DB) WrittenLines(ctx context.Context) (map[string]string, error) {
	rows, err := db.q.ListWrittenLines(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the written lines: %w", err)
	}
	lines := make(map[string]string, len(rows))
	for _, row := range rows {
		lines[row.Subject] = row.Line
	}
	return lines, nil
}

// StartRepair stores a repair that works now, and returns its id. It has a Kind, Skills or a Subject, and an Agent.
func (db *DB) StartRepair(ctx context.Context, r *Repair) (id string, err error) {
	names, err := json.Marshal(append([]string{}, r.Skills...))
	if err != nil {
		return "", err
	}
	err = db.inTx(ctx, func(q *codingsqlite.Queries) error {
		row, err := q.AddRepair(ctx, codingsqlite.AddRepairParams{Kind: r.Kind, Skills: string(names), Subject: orNull(r.Subject), Agent: string(r.Agent), Now: time.Now().UnixMicro()})
		id = repairID(row)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("store a repair: %w", err)
	}
	return id, nil
}

// RepairIsAlive notes that the agent of a repair still works. It returns false when the repair is over, such as when
// the user stopped it in another server.
func (db *DB) RepairIsAlive(ctx context.Context, id string) (alive bool, err error) {
	number, err := repairRow(id)
	if err != nil {
		return false, err
	}
	err = db.inTx(ctx, func(q *codingsqlite.Queries) error {
		n, err := q.RepairIsAlive(ctx, codingsqlite.RepairIsAliveParams{Now: time.Now().UnixMicro(), ID: number})
		alive = n > 0
		return err
	})
	return alive, err
}

// StopDeadRepairs ends the repairs whose server did not say for so long that the agent works.
func (db *DB) StopDeadRepairs(ctx context.Context, silent time.Duration) error {
	return db.inTx(ctx, func(q *codingsqlite.Queries) error {
		now := time.Now()
		micro := now.UnixMicro()
		_, err := q.StopDeadRepairs(ctx, codingsqlite.StopDeadRepairsParams{Now: &micro, Before: now.Add(-silent).UnixMicro()})
		return err
	})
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

// EndRepair stores what became of the work: RepairReady with files or a line, RepairFailed or RepairStopped. It changes
// nothing when the user stopped the repair before.
func (db *DB) EndRepair(ctx context.Context, id string, end *Repair) error {
	number, err := repairRow(id)
	if err != nil {
		return err
	}
	now := time.Now().UnixMicro()
	err = db.inTx(ctx, func(q *codingsqlite.Queries) error {
		settings, err := q.GetSettings(ctx)
		if err != nil {
			return err
		}
		// The words of the agent are its own, and can have anything from the files in them.
		words := func(text string) *string {
			if settings.HideText == 1 {
				return nil
			}
			return orNull(cleanAnswer(text).text)
		}
		state, line := end.State, words(end.Line)
		files := end.Files
		if settings.HideText == 1 && (end.Line != "" || end.Kind == KindNewSkill) { // The user hides texts since the start.
			state, files = RepairStopped, nil
		}
		var skills *string
		if len(end.Skills) > 0 {
			names, err := json.Marshal(end.Skills)
			if err != nil {
				return err
			}
			text := string(names)
			skills = &text
		}
		n, err := q.EndRepair(ctx, codingsqlite.EndRepairParams{State: string(state), Skills: skills, Says: words(end.Says), Line: line, Problem: orNull(end.Problem), Quote: words(end.Quote), Now: &now, ID: number})
		if err != nil || n == 0 {
			return err
		}
		if state == RepairReady { // The older answer about the same rules is out of date.
			if err := q.DiscardOlderCompared(ctx, codingsqlite.DiscardOlderComparedParams{Now: &now, ID: number}); err != nil {
				return err
			}
		}
		for i := range files {
			file := &files[i]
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

// SaveRepair writes the files of these skills, or of all when skills is empty. Which ones it writes is stored before
// the first one changes, so that DiscardRepair and another SaveRepair can bring them back after a crash.
func (db *DB) SaveRepair(ctx context.Context, id string, skills []string) error {
	ctx = context.WithoutCancel(ctx)
	isChosen := func(file *RepairFile) bool { return len(skills) == 0 || slices.Contains(skills, file.Skill) }
	mark := func(r *Repair) error {
		if r.Line != "" {
			return fmt.Errorf("%w: a line is added as an advice", ErrRepairState)
		}
		if !slices.ContainsFunc(r.Files, func(file RepairFile) bool { return isChosen(&file) }) { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
			return ErrNotFound
		}
		return nil
	}
	if err := db.markRepair(ctx, id, isChosen, mark); err != nil {
		return err
	}
	err := db.decideRepair(ctx, id, RepairReady, RepairSaved, func(_ *codingsqlite.Queries, r *Repair) error {
		for i := range r.Files {
			if file := &r.Files[i]; file.Saved != isChosen(file) && !file.IsDone() {
				return fmt.Errorf("%w: another save began", ErrRepairState)
			}
		}
		return agentsetup.ReplaceAll(r.saved())
	})
	if err != nil && !errors.Is(err, ErrRepairState) {
		none := func(*RepairFile) bool { return false }
		err = errors.Join(err, db.markRepair(ctx, id, none, func(*Repair) error { return nil }))
	}
	if err != nil {
		return err
	}
	db.answerRepair(ctx, id, DecisionApplied)
	return nil
}

// answerRepair notes for the finding that asked for a new skill that it is there, or gone again. The file is written
// already, so an error here is none of the user's: they can still say themselves what they did.
func (db *DB) answerRepair(ctx context.Context, id string, state DecisionState) {
	err := func() error {
		r, err := db.Repair(ctx, id)
		if err != nil || r.Kind != KindNewSkill || len(r.Skills) != 1 {
			return err
		}
		f, err := db.Finding(ctx, r.Subject)
		if errors.Is(err, ErrNotFound) {
			return nil // Its sessions were deleted.
		}
		if err != nil {
			return err
		}
		if state == DecisionOpen {
			if f.Decision.State != DecisionApplied || f.Decision.Skill != r.Skills[0] {
				return nil // The user said something else since.
			}
			return db.Decide(ctx, []string{f.ID}, &Decision{State: DecisionOpen})
		}
		return db.Decide(ctx, []string{f.ID}, &Decision{State: state, Skill: r.Skills[0]})
	}()
	if err != nil {
		slog.Warn("coding_repair_not_answered", "id", id, "err", err)
	}
}

// markRepair stores which files of a ready repair are about to change, and brings those back that a SaveRepair before
// a crash left with the new text.
func (db *DB) markRepair(ctx context.Context, id string, isChosen func(*RepairFile) bool, check func(*Repair) error) error {
	return db.inTx(ctx, func(q *codingsqlite.Queries) error {
		r, err := getRepair(ctx, q, id)
		if err != nil {
			return err
		}
		if r.State != RepairReady {
			return fmt.Errorf("%w: it is %s", ErrRepairState, r.State)
		}
		if err := check(r); err != nil {
			return err
		}
		if err := r.bringBack(); err != nil {
			return err
		}
		for i := range r.Files {
			// What has the new text already is the work of the user, and no undo takes it away.
			isOurs := isChosen(&r.Files[i]) && !r.Files[i].IsDone()
			if err := q.SetRepairFileSaved(ctx, codingsqlite.SetRepairFileSavedParams{Saved: flag(isOurs), Repair: r.id, Place: int64(i)}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repair) saved() (files []agentsetup.Replacement) {
	for i := range r.Files {
		if r.Files[i].Saved {
			files = append(files, r.Files[i].Replacement)
		}
	}
	return files
}

// bringBack undoes what is done of the marked files, and leaves alone what the user changed since.
func (r *Repair) bringBack() error {
	var files []agentsetup.Replacement
	for _, file := range r.saved() { //nolint:gocritic // rangeValCopy: a few files.
		if file.IsDone() {
			files = append(files, file.Back())
		}
	}
	return agentsetup.ReplaceAll(files)
}

// UndoRepair writes the text that was there before, and forgets the changes.
func (db *DB) UndoRepair(ctx context.Context, id string) error {
	err := db.decideRepair(ctx, id, RepairSaved, RepairUndone, func(q *codingsqlite.Queries, r *Repair) error {
		files := r.saved()
		for i := range files {
			files[i] = files[i].Back()
		}
		if err := agentsetup.ReplaceAll(files); err != nil {
			return err
		}
		return forgetFiles(ctx, q, r)
	})
	if err != nil {
		return err
	}
	db.answerRepair(context.WithoutCancel(ctx), id, DecisionOpen)
	return nil
}

// forgetFiles takes away the text of the user's files, which nobody needs any more, and what the agent said of it.
func forgetFiles(ctx context.Context, q *codingsqlite.Queries, r *Repair) error {
	return errors.Join(q.DeleteRepairFiles(ctx, r.id), q.ForgetWordsOfRepair(ctx, r.id))
}

// DiscardRepair forgets the changes, which are in no skill, except for some after a crash: those come back.
func (db *DB) DiscardRepair(ctx context.Context, id string) error {
	return db.decideRepair(ctx, id, RepairReady, RepairDiscarded, func(q *codingsqlite.Queries, r *Repair) error {
		if err := r.bringBack(); err != nil {
			return err
		}
		return forgetFiles(ctx, q, r)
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
