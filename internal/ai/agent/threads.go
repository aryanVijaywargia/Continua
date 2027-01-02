package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/store"
)

// The scopes of a thread (store.AIThread).
const (
	ScopeProject = "project"
	ScopeTrace   = "trace"
	ScopeSession = "session"
	ScopeRun     = "run"
)

// CreateThread stores a new thread. Every scope but ScopeProject needs the id of its
// trace, session or engine run. A thread without a title gets one from its first message.
func (r *Runner) CreateThread(ctx context.Context, projectID uuid.UUID, scopeKind string, scopeID uuid.UUID, title string) (store.AIThread, error) {
	thread := store.AIThread{ProjectID: projectID, ScopeKind: scopeKind, Title: strings.TrimSpace(validText(title))}
	switch scopeKind {
	case ScopeProject:
		if scopeID != uuid.Nil {
			return store.AIThread{}, fmt.Errorf("%w: a thread about the project has no scope_id", ErrInvalidRequest)
		}
	case ScopeTrace, ScopeSession, ScopeRun:
		if scopeID == uuid.Nil {
			return store.AIThread{}, fmt.Errorf("%w: a thread about a %s needs its id in scope_id", ErrInvalidRequest, scopeKind)
		}
		thread.ScopeID = scopeID.String()
	default:
		return store.AIThread{}, fmt.Errorf("%w: scope_kind %q: want project, trace, session or run", ErrInvalidRequest, scopeKind)
	}
	if thread.Title != titleOf(thread.Title) {
		return store.AIThread{}, fmt.Errorf("%w: a title has one line of at most %d characters", ErrInvalidRequest, maxTitle)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return store.AIThread{}, fmt.Errorf("new thread id: %w", err)
	}
	thread.ID = id
	thread.CreatedAt = time.Now().UTC()
	thread.UpdatedAt = thread.CreatedAt
	if err := r.store.CreateAIThread(ctx, &thread); err != nil {
		return store.AIThread{}, fmt.Errorf("store the thread: %w", err)
	}
	return thread, nil
}
