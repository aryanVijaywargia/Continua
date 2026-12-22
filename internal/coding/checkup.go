package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
)

// ErrTextHidden reports that the user does not want text to be stored.
var ErrTextHidden = errors.New("the setting hide_text is on, so no text is stored")

// SummaryLimit is how many bytes of a summary are stored.
const SummaryLimit = 2_000

// sameCheckup is how long a check-up that runs again is still the same one.
const sameCheckup = 24 * time.Hour

// Checkup is one look at a project with its user.
type Checkup struct {
	At time.Time
	// Claims has the ids of what it said.
	Claims []string
	// Summary is what the agent of the user wrote about it, or "".
	Summary string
}

// Checkup returns the last check-up of a project, or nil.
func (db *DB) Checkup(ctx context.Context, project string) (*Checkup, error) {
	last, err := db.checkups(ctx, project)
	if err != nil || len(last) == 0 {
		return nil, err
	}
	return &last[0].Checkup, nil
}

type storedCheckup struct {
	id int64
	Checkup
}

// checkups returns the last two check-ups of a project, the newest first.
func (db *DB) checkups(ctx context.Context, project string) ([]storedCheckup, error) {
	rows, err := db.q.ListLastCheckups(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("read the check-ups: %w", err)
	}
	last := make([]storedCheckup, len(rows))
	for i := range rows {
		last[i] = storedCheckup{rows[i].ID, Checkup{At: timeOf(rows[i].At), Summary: deref(rows[i].Summary)}}
		if err := json.Unmarshal([]byte(rows[i].Claims), &last[i].Claims); err != nil {
			return nil, fmt.Errorf("read the claims of a check-up: %w", err)
		}
	}
	return last, nil
}

// AddCheckup stores a check-up of a project and returns the one before it, or nil. One that runs
// again within a day is still the same, so what was new in it stays new.
func (db *DB) AddCheckup(ctx context.Context, project string, claims []string, now time.Time) (before *Checkup, err error) {
	last, err := db.checkups(ctx, project)
	if err != nil {
		return nil, err
	}
	ids, err := json.Marshal(append([]string{}, claims...))
	if err != nil {
		return nil, err
	}
	again := len(last) > 0 && now.Sub(last[0].At) < sameCheckup
	err = db.write(ctx, func(q *codingsqlite.Queries) error {
		if again {
			return q.RepeatCheckup(ctx, codingsqlite.RepeatCheckupParams{Claims: string(ids), ID: last[0].id})
		}
		return q.AddCheckup(ctx, codingsqlite.AddCheckupParams{Project: project, At: now.UnixMicro(), Claims: string(ids)})
	})
	if err != nil {
		return nil, fmt.Errorf("store a check-up: %w", err)
	}
	if again {
		last = last[1:]
	}
	if len(last) == 0 {
		return nil, nil
	}
	return &last[0].Checkup, nil
}

// SaveSummary stores the summary of the last check-up of a project, masked and cut. It fails with
// ErrNotFound when there was none.
func (db *DB) SaveSummary(ctx context.Context, project, summary string) error {
	text := maskAndCut(summary, SummaryLimit).text
	stored := int64(0)
	err := db.write(ctx, func(q *codingsqlite.Queries) error {
		settings, err := q.GetSettings(ctx)
		if err != nil {
			return err
		}
		if settings.HideText == 1 {
			return ErrTextHidden
		}
		stored, err = q.SetSummary(ctx, codingsqlite.SetSummaryParams{Summary: &text, Project: project})
		return err
	})
	switch {
	case err != nil:
		return fmt.Errorf("store the summary of a check-up: %w", err)
	case stored == 0:
		return ErrNotFound
	}
	return nil
}
