package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// CreateAIThread implements store.Store.
func (s *Store) CreateAIThread(ctx context.Context, thread *store.AIThread) error {
	return s.writeTx(ctx, func(tx *Tx) error {
		if err := tx.q.CreateAIThread(ctx, platformsqlite.CreateAIThreadParams{
			ID:        thread.ID,
			ProjectID: thread.ProjectID,
			ScopeKind: thread.ScopeKind,
			ScopeID:   thread.ScopeID,
			Title:     thread.Title,
			Now:       thread.CreatedAt.UnixMicro(),
		}); err != nil || thread.ScopeID == "" {
			return err
		}
		return tx.addAIThreadSource(ctx, thread.ID, thread.ScopeID)
	})
}

// GetAIThread implements store.Store.
func (s *Store) GetAIThread(ctx context.Context, scope store.Scope, id uuid.UUID) (store.AIThread, error) {
	row, err := s.q.GetAIThread(ctx, platformsqlite.GetAIThreadParams{ID: id, ProjectID: scope.ProjectID()})
	if errors.Is(err, sql.ErrNoRows) {
		return store.AIThread{}, store.ErrNotFound
	}
	if err != nil {
		return store.AIThread{}, err
	}
	return aiThreadFromRow(&row), nil
}

// ListAIThreads implements store.Store.
func (s *Store) ListAIThreads(
	ctx context.Context, scope store.Scope, filter store.AIThreadFilter, limit, offset int32,
) ([]store.AIThread, error) {
	rows, err := s.q.ListAIThreads(ctx, platformsqlite.ListAIThreadsParams{
		ProjectID:   scope.ProjectID(),
		ScopeKind:   filter.ScopeKind,
		ScopeID:     filter.ScopeID,
		LimitCount:  int64(limit),
		OffsetCount: int64(offset),
	})
	if err != nil {
		return nil, err
	}
	threads := make([]store.AIThread, len(rows))
	for i := range rows {
		threads[i] = aiThreadFromRow(&rows[i])
	}
	return threads, nil
}

// DeleteAIThread implements store.Store.
func (s *Store) DeleteAIThread(ctx context.Context, scope store.Scope, id uuid.UUID) error {
	return s.writeTx(ctx, func(tx *Tx) error {
		deleted, err := tx.q.DeleteAIThread(ctx, platformsqlite.DeleteAIThreadParams{ID: id, ProjectID: scope.ProjectID()})
		if err == nil && deleted == 0 {
			return store.ErrNotFound
		}
		return err
	})
}

// CreateAIRun implements store.Store.
func (s *Store) CreateAIRun(ctx context.Context, run *store.AIRun, title string, first *store.AIStep) error {
	return s.writeTx(ctx, func(tx *Tx) error {
		started := run.StartedAt.UnixMicro()
		if err := tx.q.CreateAIRun(ctx, platformsqlite.CreateAIRunParams{
			ID:        run.ID,
			ThreadID:  run.ThreadID,
			Mode:      run.Mode,
			Status:    run.Status,
			Provider:  run.Provider,
			Model:     run.Model,
			StartedAt: started,
		}); isForeignKeyViolation(err) {
			return store.ErrNotFound
		} else if err != nil {
			return err
		}
		if err := tx.q.TouchAIThread(ctx, platformsqlite.TouchAIThreadParams{ID: run.ThreadID, Title: title, Now: started}); err != nil {
			return err
		}
		return tx.insertAIStep(ctx, first)
	})
}

// GetAIRun implements store.Store.
func (s *Store) GetAIRun(ctx context.Context, scope store.Scope, id uuid.UUID) (store.AIRun, error) {
	row, err := s.q.GetAIRun(ctx, platformsqlite.GetAIRunParams{ID: id, ProjectID: scope.ProjectID()})
	if errors.Is(err, sql.ErrNoRows) {
		return store.AIRun{}, store.ErrNotFound
	}
	if err != nil {
		return store.AIRun{}, err
	}
	return aiRunFromRow(&row.AiRun), nil
}

// ListAIRuns implements store.Store.
func (s *Store) ListAIRuns(ctx context.Context, threadID uuid.UUID) ([]store.AIRun, error) {
	rows, err := s.q.ListAIRuns(ctx, threadID)
	if err != nil {
		return nil, err
	}
	runs := make([]store.AIRun, len(rows))
	for i := range rows {
		runs[i] = aiRunFromRow(&rows[i])
	}
	return runs, nil
}

// SaveAIRun implements store.Store.
func (s *Store) SaveAIRun(ctx context.Context, run *store.AIRun, usage *store.AIUsage, steps ...store.AIStep) error {
	return s.writeTx(ctx, func(tx *Tx) error {
		updated, err := tx.q.UpdateAIRun(ctx, platformsqlite.UpdateAIRunParams{
			ID:           run.ID,
			Status:       run.Status,
			InputTokens:  run.InputTokens,
			OutputTokens: run.OutputTokens,
			ToolCalls:    run.ToolCalls,
			BadCitations: run.BadCitations,
			EgressBytes:  run.EgressBytes,
			Error:        run.Error,
			FinishedAt:   microsPtr(run.FinishedAt),
		})
		if err != nil {
			return err
		}
		if updated == 0 {
			return store.ErrNotFound
		}
		if usage != nil {
			if err := tx.q.AddAIUsage(ctx, platformsqlite.AddAIUsageParams(*usage)); err != nil {
				return err
			}
		}
		for i := range steps {
			if err := tx.insertAIStep(ctx, &steps[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func (t *Tx) insertAIStep(ctx context.Context, step *store.AIStep) error {
	if err := t.q.InsertAIStep(ctx, platformsqlite.InsertAIStepParams{
		RunID:         step.RunID,
		Seq:           step.Seq,
		ThreadID:      step.ThreadID,
		Kind:          step.Kind,
		Tool:          step.Tool,
		ArgsJson:      jsonText(step.Args),
		ResultJson:    jsonText(step.Result),
		Summary:       step.Summary,
		EntityIdsJson: jsonText(step.EntityIDs),
		DataJson:      jsonText(step.Data),
		DurationMs:    step.DurationMS,
		CreatedAt:     step.CreatedAt.UnixMicro(),
	}); err != nil {
		return err
	}
	for _, source := range step.SourceIDs {
		if err := t.addAIThreadSource(ctx, step.ThreadID, source.String()); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tx) addAIThreadSource(ctx context.Context, threadID uuid.UUID, source string) error {
	return t.q.AddAIThreadSource(ctx, platformsqlite.AddAIThreadSourceParams{SourceID: source, ThreadID: threadID})
}

// ListAIStepsAfter implements store.Store.
func (s *Store) ListAIStepsAfter(ctx context.Context, runID uuid.UUID, after int64, limit int32) ([]store.AIStep, error) {
	rows, err := s.q.ListAIStepsAfter(ctx, platformsqlite.ListAIStepsAfterParams{RunID: runID, After: after, LimitCount: int64(limit)})
	if err != nil {
		return nil, err
	}
	steps := make([]store.AIStep, len(rows))
	for i := range rows {
		steps[i] = aiStepFromRow(&rows[i])
	}
	return steps, nil
}

// ListAIThreadSteps implements store.Store.
func (s *Store) ListAIThreadSteps(ctx context.Context, threadID uuid.UUID) ([]store.AIStep, error) {
	rows, err := s.q.ListAIThreadSteps(ctx, threadID)
	if err != nil {
		return nil, err
	}
	steps := make([]store.AIStep, len(rows))
	for i := range rows {
		row := platformsqlite.ListAIStepsAfterRow(rows[i])
		steps[i] = aiStepFromRow(&row)
	}
	return steps, nil
}

// GetAIStepResult implements store.Store.
func (s *Store) GetAIStepResult(ctx context.Context, scope store.Scope, runID uuid.UUID, seq int64) (json.RawMessage, error) {
	result, err := s.q.GetAIStepResult(ctx, platformsqlite.GetAIStepResultParams{RunID: runID, Seq: seq, ProjectID: scope.ProjectID()})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return jsonRaw(result), nil
}

// InterruptAIRuns implements store.Store.
func (s *Store) InterruptAIRuns(ctx context.Context, scope store.Scope, now time.Time, data json.RawMessage) error {
	return s.writeTx(ctx, func(tx *Tx) error {
		us := now.UnixMicro()
		if err := tx.q.InsertInterruptedAISteps(ctx, platformsqlite.InsertInterruptedAIStepsParams{
			ProjectID: scope.ProjectID(),
			DataJson:  string(data),
			Now:       us,
		}); err != nil {
			return err
		}
		return tx.q.InterruptAIRuns(ctx, platformsqlite.InterruptAIRunsParams{ProjectID: scope.ProjectID(), Now: &us})
	})
}

// AITokensOn implements store.Store.
func (s *Store) AITokensOn(ctx context.Context, day string) (int64, error) {
	return s.q.AITokensOn(ctx, day)
}

func aiThreadFromRow(row *platformsqlite.AiThread) store.AIThread {
	return store.AIThread{
		ID:        row.ID,
		ProjectID: row.ProjectID,
		ScopeKind: row.ScopeKind,
		ScopeID:   row.ScopeID,
		Title:     row.Title,
		CreatedAt: fromMicros(row.CreatedAt),
		UpdatedAt: fromMicros(row.UpdatedAt),
	}
}

func aiRunFromRow(row *platformsqlite.AiRun) store.AIRun {
	return store.AIRun{
		ID:           row.ID,
		ThreadID:     row.ThreadID,
		Mode:         row.Mode,
		Status:       row.Status,
		Provider:     row.Provider,
		Model:        row.Model,
		InputTokens:  row.InputTokens,
		OutputTokens: row.OutputTokens,
		ToolCalls:    row.ToolCalls,
		BadCitations: row.BadCitations,
		EgressBytes:  row.EgressBytes,
		Error:        row.Error,
		StartedAt:    fromMicros(row.StartedAt),
		FinishedAt:   fromMicrosPtr(row.FinishedAt),
	}
}

func aiStepFromRow(row *platformsqlite.ListAIStepsAfterRow) store.AIStep {
	return store.AIStep{
		RunID:      row.RunID,
		Seq:        row.Seq,
		ThreadID:   row.ThreadID,
		Kind:       row.Kind,
		Tool:       row.Tool,
		Args:       jsonRaw(row.ArgsJson),
		Summary:    row.Summary,
		EntityIDs:  jsonRaw(row.EntityIdsJson),
		Data:       jsonRaw(row.DataJson),
		DurationMS: row.DurationMs,
		CreatedAt:  fromMicros(row.CreatedAt),
	}
}
