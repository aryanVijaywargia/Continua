package journal

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/enginesqlite"
)

// ExecutorKind is what kind of process runs calls.
type ExecutorKind string

// The executor kinds: an MCP shim, a CLI undo run and an SDK process.
const (
	ExecutorKindShim ExecutorKind = "shim"
	ExecutorKindCLI  ExecutorKind = "cli"
	ExecutorKindSDK  ExecutorKind = "sdk"
)

// RunBinding is how an executor got its run.
type RunBinding string

// The run bindings. A fixed run is the one of CONTINUA_RUN_ID or of a `continua run` among the
// ancestor processes, and no call changes it. The others are the last run that the trace
// context of a call named, or that the server opened for a call without one.
const (
	RunBindingFixed      RunBinding = "fixed"
	RunBindingContext    RunBinding = "context"
	RunBindingConnection RunBinding = "connection"
)

// ClientInfo is the MCP clientInfo that the agent sent in initialize, or the name and key of an
// SDK run.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Key     string `json:"key,omitempty"`
}

// Executor is a process that runs calls with the user's environment. An undo with no
// live shim starts the upstream again in Cwd. It holds no environment value.
type Executor struct {
	// ID is the id that the executor chose.
	ID     string
	Kind   ExecutorKind
	Server *string
	// UpstreamArgv is the command of a stdio upstream and UpstreamURL the address of an
	// HTTP one. A shim replaces what looks like a secret in them with a placeholder.
	UpstreamArgv []string
	UpstreamURL  *string
	// UpstreamSHA256 is the hash of the exact command or URL, so two executors of one
	// upstream compare equal, and an upstream with a placeholder shows that it has one.
	UpstreamSHA256 *string
	Cwd            string
	// PIDChain is the executor's ancestor processes, parent first.
	PIDChain     []Process
	ClientInfo   *ClientInfo
	CaptureGroup *string
	// RunID is the run that the executor is bound to, and RunBinding how it got it. Without a
	// run it is "".
	RunID      *uuid.UUID
	RunBinding RunBinding
	// PassID is the life of the agent process that the executor works for (#735). It is set
	// with a run of a trace context or of a connection, which the next executor of the pass
	// takes.
	PassID       *string
	RegisteredAt time.Time
	UpdatedAt    time.Time
}

// RegisterExecutor stores e, or updates the executor with the same id. RegisteredAt
// keeps the time of the first registration, which is the transaction's time when it is zero, and
// UpdatedAt is the transaction's time. A nil
// RunID keeps the run that the executor is bound to, and its binding, and a nil PassID its
// pass.
func (t *Tx) RegisterExecutor(ctx context.Context, e *Executor) (Executor, error) {
	// The column is NOT NULL: an executor with no known parent has an empty chain.
	pidChain, err := json.Marshal(append([]Process{}, e.PIDChain...))
	if err != nil {
		return Executor{}, fmt.Errorf("encode executor %q: %w", e.ID, err)
	}
	var c codec
	params := enginesqlite.RegisterExecutorParams{
		ExecutorID:     e.ID,
		Kind:           string(e.Kind),
		Server:         e.Server,
		UpstreamArgv:   c.encode(e.UpstreamArgv),
		UpstreamUrl:    e.UpstreamURL,
		UpstreamSha256: e.UpstreamSHA256,
		Cwd:            e.Cwd,
		PidChain:       string(pidChain),
		ClientInfo:     c.encode(e.ClientInfo),
		CaptureGroup:   e.CaptureGroup,
		RunID:          e.RunID,
		PassID:         e.PassID,
		RegisteredAt:   t.now.UnixMicro(),
		Now:            t.now.UnixMicro(),
	}
	if !e.RegisteredAt.IsZero() {
		params.RegisteredAt = e.RegisteredAt.UnixMicro()
	}
	if c.err != nil {
		return Executor{}, fmt.Errorf("encode executor %q: %w", e.ID, c.err)
	}
	if e.RunID != nil {
		params.RunBinding = optionalText(&e.RunBinding)
	}
	row, err := t.q.RegisterExecutor(ctx, params)
	if err != nil {
		return Executor{}, fmt.Errorf("register executor %q: %w", e.ID, err)
	}
	return executorFromRow(&row)
}

// Executor returns the executor with this id.
func (r reader) Executor(ctx context.Context, id string) (Executor, error) {
	row, err := r.q.GetExecutor(ctx, id)
	if err != nil {
		return Executor{}, rowErr(err, fmt.Sprintf("executor %q", id))
	}
	return executorFromRow(&row)
}

// RunHolder returns the SDK executor of the run that registered last.
func (r reader) RunHolder(ctx context.Context, runID uuid.UUID) (Executor, error) {
	row, err := r.q.GetRunHolder(ctx, &runID)
	if err != nil {
		return Executor{}, rowErr(err, fmt.Sprintf("SDK executor of run %s", runID))
	}
	return executorFromRow(&row)
}

// PassExecutor returns the newest executor of the pass that is bound to the run of a trace
// context or of a connection in the project (#735).
func (r reader) PassExecutor(ctx context.Context, projectID uuid.UUID, passID string) (Executor, error) {
	row, err := r.q.GetPassExecutor(ctx, enginesqlite.GetPassExecutorParams{PassID: &passID, ProjectID: projectID})
	if err != nil {
		return Executor{}, rowErr(err, fmt.Sprintf("executor of pass %q", passID))
	}
	return executorFromRow(&row)
}

// PassRuns returns the runs of the project that the last MCP sessions of the pass joined.
func (r reader) PassRuns(ctx context.Context, projectID uuid.UUID, passID string) ([]uuid.UUID, error) {
	runs, err := r.q.ListPassRuns(ctx, enginesqlite.ListPassRunsParams{ProjectID: projectID, PassID: &passID})
	if err != nil {
		return nil, fmt.Errorf("list the runs of pass %q: %w", passID, err)
	}
	return runs, nil
}

// Executor returns the executor with this id.
func (s *Store) Executor(ctx context.Context, id string) (Executor, error) {
	return read(ctx, s, fmt.Errorf("executor %q: %w", id, ErrNotFound), func(r reader) (Executor, error) {
		return r.Executor(ctx, id)
	})
}

func executorFromRow(row *enginesqlite.EngineExecutor) (Executor, error) {
	e := Executor{
		ID:             row.ExecutorID,
		Kind:           ExecutorKind(row.Kind),
		Server:         row.Server,
		UpstreamURL:    row.UpstreamUrl,
		UpstreamSHA256: row.UpstreamSha256,
		Cwd:            row.Cwd,
		CaptureGroup:   row.CaptureGroup,
		RunID:          row.RunID,
		PassID:         row.PassID,
		RegisteredAt:   fromMicros(row.RegisteredAt),
		UpdatedAt:      fromMicros(row.UpdatedAt),
	}
	// A run that was deleted leaves its binding.
	if row.RunID != nil && row.RunBinding != nil {
		e.RunBinding = RunBinding(*row.RunBinding)
	}
	var c codec
	c.decode(row.UpstreamArgv, &e.UpstreamArgv)
	c.decode(&row.PidChain, &e.PIDChain)
	c.decode(row.ClientInfo, &e.ClientInfo)
	if c.err != nil {
		return Executor{}, fmt.Errorf("decode executor %q: %w", row.ExecutorID, c.err)
	}
	return e, nil
}
