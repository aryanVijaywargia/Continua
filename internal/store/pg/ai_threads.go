package pg

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// CreateAIThread implements store.Store.
func (s *Store) CreateAIThread(ctx context.Context, thread *store.AIThread) error {
	return s.inTx(ctx, func(tx *Tx) error {
		if err := tx.q.CreateAIThread(ctx, platform.CreateAIThreadParams{
			ID:        thread.ID,
			ProjectID: thread.ProjectID,
			ScopeKind: thread.ScopeKind,
			ScopeID:   thread.ScopeID,
			Title:     thread.Title,
			Now:       thread.CreatedAt,
		}); err != nil || thread.ScopeID == "" {
			return err
		}
		return tx.addAIThreadSource(ctx, thread.ID, thread.ScopeID)
	})
}

// GetAIThread implements store.Store.
func (s *Store) GetAIThread(ctx context.Context, scope store.Scope, id uuid.UUID) (store.AIThread, error) {
	row, err := s.q.GetAIThread(ctx, platform.GetAIThreadParams{ID: id, ProjectID: scope.ProjectID()})
	if errors.Is(err, pgx.ErrNoRows) {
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
	rows, err := s.q.ListAIThreads(ctx, platform.ListAIThreadsParams{
		ProjectID:   scope.ProjectID(),
		ScopeKind:   filter.ScopeKind,
		ScopeID:     filter.ScopeID,
		LimitCount:  limit,
		OffsetCount: offset,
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
	deleted, err := s.q.DeleteAIThread(ctx, platform.DeleteAIThreadParams{ID: id, ProjectID: scope.ProjectID()})
	if err == nil && deleted == 0 {
		return store.ErrNotFound
	}
	return err
}

// CreateAIRun implements store.Store.
func (s *Store) CreateAIRun(ctx context.Context, run *store.AIRun, title string, first *store.AIStep) error {
	return s.inTx(ctx, func(tx *Tx) error {
		if err := tx.q.CreateAIRun(ctx, platform.CreateAIRunParams{
			ID:        run.ID,
			ThreadID:  run.ThreadID,
			Mode:      run.Mode,
			Status:    run.Status,
			Provider:  run.Provider,
			Model:     run.Model,
			StartedAt: run.StartedAt,
		}); sqlState(err) == sqlStateForeignKeyViolation {
			return store.ErrNotFound
		} else if err != nil {
			return err
		}
		if err := tx.q.TouchAIThread(ctx, platform.TouchAIThreadParams{ID: run.ThreadID, Title: title, Now: run.StartedAt}); err != nil {
			return err
		}
		return tx.insertAIStep(ctx, first)
	})
}

// GetAIRun implements store.Store.
func (s *Store) GetAIRun(ctx context.Context, scope store.Scope, id uuid.UUID) (store.AIRun, error) {
	row, err := s.q.GetAIRun(ctx, platform.GetAIRunParams{ID: id, ProjectID: scope.ProjectID()})
	if errors.Is(err, pgx.ErrNoRows) {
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
	return s.inTx(ctx, func(tx *Tx) error {
		// A source locks the thread and the update locks the run. The delete of a trace
		// locks them in this order too, so neither waits for the other.
		for i := range steps {
			for _, source := range steps[i].SourceIDs {
				if err := tx.addAIThreadSource(ctx, run.ThreadID, source.String()); sqlState(err) == sqlStateForeignKeyViolation {
					return store.ErrNotFound
				} else if err != nil {
					return err
				}
			}
		}
		updated, err := tx.q.UpdateAIRun(ctx, platform.UpdateAIRunParams{
			ID:           run.ID,
			Status:       run.Status,
			InputTokens:  run.InputTokens,
			OutputTokens: run.OutputTokens,
			ToolCalls:    run.ToolCalls,
			BadCitations: run.BadCitations,
			EgressBytes:  run.EgressBytes,
			Error:        run.Error,
			FinishedAt:   pgTimeOrNull(run.FinishedAt),
		})
		if err != nil {
			return err
		}
		if updated == 0 {
			return store.ErrNotFound
		}
		if usage != nil {
			if err := tx.q.AddAIUsage(ctx, platform.AddAIUsageParams(*usage)); err != nil {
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
	return t.q.InsertAIStep(ctx, platform.InsertAIStepParams{
		RunID:         step.RunID,
		Seq:           step.Seq,
		ThreadID:      step.ThreadID,
		Kind:          step.Kind,
		Tool:          step.Tool,
		ArgsJson:      step.Args,
		ResultJson:    step.Result,
		Summary:       step.Summary,
		EntityIdsJson: step.EntityIDs,
		DataJson:      step.Data,
		DurationMs:    step.DurationMS,
		CreatedAt:     step.CreatedAt,
	})
}

func (t *Tx) addAIThreadSource(ctx context.Context, threadID uuid.UUID, source string) error {
	return t.q.AddAIThreadSource(ctx, platform.AddAIThreadSourceParams{SourceID: source, ThreadID: threadID})
}

// ListAIStepsAfter implements store.Store.
func (s *Store) ListAIStepsAfter(ctx context.Context, runID uuid.UUID, after int64, limit int32) ([]store.AIStep, error) {
	rows, err := s.q.ListAIStepsAfter(ctx, platform.ListAIStepsAfterParams{RunID: runID, After: after, LimitCount: limit})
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
		row := platform.ListAIStepsAfterRow(rows[i])
		steps[i] = aiStepFromRow(&row)
	}
	return steps, nil
}

// GetAIStepResult implements store.Store.
func (s *Store) GetAIStepResult(ctx context.Context, scope store.Scope, runID uuid.UUID, seq int64) (json.RawMessage, error) {
	result, err := s.q.GetAIStepResult(ctx, platform.GetAIStepResultParams{RunID: runID, Seq: seq, ProjectID: scope.ProjectID()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	return result, err
}

// InterruptAIRuns implements store.Store.
func (s *Store) InterruptAIRuns(ctx context.Context, scope store.Scope, now time.Time, data json.RawMessage) error {
	return s.inTx(ctx, func(tx *Tx) error {
		if err := tx.q.InsertInterruptedAISteps(ctx, platform.InsertInterruptedAIStepsParams{
			ProjectID: scope.ProjectID(),
			DataJson:  string(data),
			Now:       now,
		}); err != nil {
			return err
		}
		return tx.q.InterruptAIRuns(ctx, platform.InterruptAIRunsParams{ProjectID: scope.ProjectID(), Now: now})
	})
}

// AITokensOn implements store.Store.
func (s *Store) AITokensOn(ctx context.Context, day string) (int64, error) {
	return s.q.AITokensOn(ctx, day)
}

func aiThreadFromRow(row *platform.AiThread) store.AIThread {
	return store.AIThread{
		ID:        row.ID,
		ProjectID: row.ProjectID,
		ScopeKind: row.ScopeKind,
		ScopeID:   row.ScopeID,
		Title:     row.Title,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}

func aiRunFromRow(row *platform.AiRun) store.AIRun {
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
		StartedAt:    row.StartedAt,
		FinishedAt:   timePtr(row.FinishedAt),
	}
}

func aiStepFromRow(row *platform.ListAIStepsAfterRow) store.AIStep {
	return store.AIStep{
		RunID:      row.RunID,
		Seq:        row.Seq,
		ThreadID:   row.ThreadID,
		Kind:       row.Kind,
		Tool:       row.Tool,
		Args:       row.ArgsJson,
		Summary:    row.Summary,
		EntityIDs:  row.EntityIdsJson,
		Data:       row.DataJson,
		DurationMS: row.DurationMs,
		CreatedAt:  row.CreatedAt,
	}
}
