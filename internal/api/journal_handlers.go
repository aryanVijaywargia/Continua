package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/policy"
	"github.com/continua-ai/continua/internal/engine/supervisor"
	"github.com/continua-ai/continua/internal/engine/undo"
	"github.com/continua-ai/continua/internal/store"
)

// The engine v2 endpoints (#578): runs, the call protocol, gates, executors, policy,
// undo and payloads. The contract has them all; each answers 501 not_implemented
// until its story builds it. Runs, calls and payloads are in journal_calls.go, gates in
// journal_gates.go, the policy in journal_policy.go, the undo in journal_undo.go.

// errNotImplemented is the code of the 501 that an engine v2 endpoint answers before
// it is built.
const errNotImplemented = "not_implemented"

// errEngineUnavailable is the code of the 501 that the engine v2 endpoints answer on a
// server without engine v2: one that stores its data in Postgres.
const errEngineUnavailable = "engine_unavailable"

// maxPIDChain bounds how many processes one registration looks up.
const maxPIDChain = 64

// sha256Pattern is a SHA-256 as the contract writes it.
var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// writeNotImplemented answers for the operation, so a client and a test can see which
// handler the route reached.
func writeNotImplemented(w http.ResponseWriter, operationID string) {
	writeError(w, http.StatusNotImplemented, errNotImplemented,
		"Engine v2 does not implement "+operationID+" yet.")
}

// RegisterExecutor implements ServerInterface.
func (s *Server) RegisterExecutor(w http.ResponseWriter, r *http.Request) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req ExecutorRegisterRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	if req.ExecutorId == "" || req.Cwd == "" || req.PidChain == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "executor_id, cwd and pid_chain are required")
		return
	}
	if req.UpstreamSha256 != nil && !sha256Pattern.MatchString(*req.UpstreamSha256) {
		writeError(w, http.StatusBadRequest, "invalid_request", "upstream_sha256 is 64 lowercase hex digits")
		return
	}
	if err := enumParamError("kind", &req.Kind, ExecutorKindShim, ExecutorKindCli, ExecutorKindSdk); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(req.PidChain) > maxPIDChain {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("pid_chain has at most %d processes", maxPIDChain))
		return
	}
	if !fromLoopback(r) {
		req.PidChain = []ProcessIdentity{} // the pids of another machine
	}
	executor, err := calls.RegisterExecutor(r.Context(), engine, projectID, executorFromAPI(&req))
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	out := executorToAPI(engine, &executor)
	if req.RunId == nil && executor.RunID != nil {
		if out.RunProject, err = s.runProject(r.Context(), engine, *executor.RunID); err != nil {
			writeEngineV2Error(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// runProject returns the name of the project of the run.
func (s *Server) runProject(ctx context.Context, engine *supervisor.Supervisor, runID uuid.UUID) (*string, error) {
	reads, err := engine.Journal(ctx)
	if err != nil {
		return nil, err
	}
	run, err := reads.Run(ctx, runID)
	if err != nil {
		return nil, err
	}
	project, err := s.store.GetProject(ctx, run.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("get the project of run %s: %w", runID, err)
	}
	return &project.Name, nil
}

// GetExecutor implements ServerInterface.
func (s *Server) GetExecutor(w http.ResponseWriter, r *http.Request, id ExecutorId) {
	engine, ok := s.engineV2(w)
	if !ok {
		return
	}
	reads, err := engine.Journal(r.Context())
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	executor, err := reads.Executor(r.Context(), id)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, executorToAPI(engine, &executor))
}

// AttachExecutor implements ServerInterface. It returns when the executor's connection
// closes, which the OS does at once for a process that dies, or when the server stops.
func (s *Server) AttachExecutor(w http.ResponseWriter, r *http.Request, id ExecutorId) {
	engine, ok := s.engineV2(w)
	if !ok {
		return
	}
	detach, err := engine.Attach(r.Context(), id)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	defer detach()
	// The stream outlives the server's write timeout.
	stream := http.NewResponseController(w)
	if err := stream.SetWriteDeadline(time.Time{}); err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	heartbeat := time.NewTicker(s.attachHeartbeat)
	defer heartbeat.Stop()
	for {
		if err := stream.Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-engine.Stopping():
			return
		case <-heartbeat.C:
			if _, err := io.WriteString(w, "\n"); err != nil {
				return
			}
		}
	}
}

func (*Server) PollExecutor(w http.ResponseWriter, _ *http.Request) {
	writeNotImplemented(w, "pollExecutor")
}

// engineV2 returns the engine. On a server that stores its data in Postgres, it answers
// 501 engine_unavailable and returns false.
func (s *Server) engineV2(w http.ResponseWriter) (*supervisor.Supervisor, bool) {
	if s.engine == nil {
		writeError(w, http.StatusNotImplemented, errEngineUnavailable,
			"Engine v2 stores its journal in the SQLite file, and this server stores its data in Postgres. "+
				"To use it, start the server without DATABASE_URL.")
		return nil, false
	}
	return s.engine, true
}

// writeEngineV2Error answers an error of the engine's supervisor or journal.
func writeEngineV2Error(w http.ResponseWriter, r *http.Request, err error) {
	var busy *store.ConflictError
	var changed *calls.RunChangedError
	var policyChanged *policy.ChangedError
	switch {
	// Before ErrOwnedElsewhere: the error of a read that cannot migrate is both.
	case errors.Is(err, journal.ErrSchemaOutdated):
		message := "The engine tables are from an older continua, and this command only reads. Start the Continua " +
			"server once. It migrates them when you open its Engine runs page."
		if errors.Is(err, supervisor.ErrOwnedElsewhere) {
			message = "The engine tables are from an older continua, and another continua process owns the engine, so " +
				"this one cannot migrate them. Stop the other process and try again."
		}
		writeError(w, http.StatusConflict, "engine_schema_outdated", message)
	case errors.Is(err, journal.ErrSchemaTooNew):
		writeError(w, http.StatusConflict, "engine_schema_too_new",
			"A newer continua wrote the engine tables. Upgrade this one to use them.")
	case errors.Is(err, supervisor.ErrOwnedElsewhere):
		writeError(w, http.StatusConflict, "engine_owned_elsewhere",
			"Another continua process owns the engine of this home. Send engine requests to it, or stop it. "+
				"Do not delete its lock files: two processes would then own the engine.")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, journal.ErrGateConflict):
		writeError(w, http.StatusConflict, "gate_conflict", "Another decision or claim on the gate came first.")
	case errors.Is(err, journal.ErrTraceHasRun):
		writeError(w, http.StatusConflict, "trace_has_run", "The trace has a run already.")
	case errors.Is(err, calls.ErrInvalidCall):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, calls.ErrRunEnded):
		writeError(w, http.StatusConflict, "run_ended", err.Error())
	case errors.Is(err, calls.ErrInvalidFork):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, undo.ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, undo.ErrRunning):
		writeError(w, http.StatusConflict, "undo_running", err.Error())
	case errors.Is(err, undo.ErrConflict):
		writeError(w, http.StatusConflict, "undo_item_conflict", err.Error())
	case errors.Is(err, calls.ErrNotReplay):
		writeError(w, http.StatusConflict, "run_not_replay", err.Error())
	case errors.Is(err, calls.ErrNotArmed):
		writeError(w, http.StatusConflict, "run_not_armed", err.Error())
	case errors.As(err, &changed):
		writeJSON(w, http.StatusConflict, EngineConflictError{
			Code: "run_changed", Message: changed.Error(), RunId: &changed.RunID,
		})
	case errors.Is(err, calls.ErrOtherProject):
		writeError(w, http.StatusConflict, "run_in_other_project", err.Error())
	case errors.Is(err, calls.ErrNotAttached):
		writeError(w, http.StatusConflict, "executor_not_attached", err.Error())
	case errors.Is(err, calls.ErrRunBusy):
		writeError(w, http.StatusConflict, "run_busy", err.Error())
	case errors.Is(err, calls.ErrRunTaken):
		writeError(w, http.StatusConflict, "run_taken", err.Error())
	case errors.Is(err, calls.ErrOtherProgram):
		writeError(w, http.StatusConflict, "run_has_other_key", err.Error())
	case errors.Is(err, calls.ErrWithdrawn):
		writeError(w, http.StatusConflict, "call_withdrawn", err.Error())
	case errors.Is(err, calls.ErrAnswerUnread):
		writeError(w, http.StatusConflict, "answer_unread", err.Error())
	case errors.Is(err, calls.ErrCallIDReused):
		writeError(w, http.StatusConflict, "client_call_id_reused", err.Error())
	case errors.As(err, &policyChanged):
		writeError(w, http.StatusConflict, "policy_changed", err.Error())
	case errors.Is(err, calls.ErrInvalidPolicy):
		writeError(w, http.StatusConflict, "invalid_policy", err.Error())
	case errors.Is(err, calls.ErrNotHeld):
		writeError(w, http.StatusConflict, "call_not_held", err.Error())
	case errors.Is(err, journal.ErrPayloadTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large",
			"The value is over 8 MiB, and nothing was stored. A call with such arguments has no step: do not send it "+
				"upstream.")
	case errors.Is(err, journal.ErrPayloadDamaged):
		slog.ErrorContext(r.Context(), "engine_payload_damaged", "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "payload_damaged",
			"The stored value does not match its hash, so the SQLite file is damaged. The value is not shown.")
	case errors.Is(err, supervisor.ErrStopping):
		writeError(w, http.StatusServiceUnavailable, "server_stopping", "The server is stopping.")
	case errors.As(err, &busy):
		writeError(w, http.StatusServiceUnavailable, "engine_busy",
			"Another program holds the write lock of the SQLite file. Nothing was written; try again.")
	case r.Context().Err() != nil:
		// The client is gone, and nothing failed.
		writeError(w, http.StatusServiceUnavailable, "request_cancelled", "The client closed the request.")
	default:
		slog.ErrorContext(r.Context(), "engine_request_failed", "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to handle the engine request")
	}
}

func executorFromAPI(req *ExecutorRegisterRequest) *journal.Executor {
	executor := &journal.Executor{
		ID:             req.ExecutorId,
		Kind:           journal.ExecutorKind(req.Kind),
		Server:         req.Server,
		UpstreamURL:    req.UpstreamUrl,
		UpstreamSHA256: req.UpstreamSha256,
		Cwd:            req.Cwd,
		CaptureGroup:   req.CaptureGroup,
		RunID:          req.RunId,
	}
	if req.UpstreamArgv != nil {
		executor.UpstreamArgv = *req.UpstreamArgv
	}
	for _, p := range req.PidChain {
		executor.PIDChain = append(executor.PIDChain, journal.Process{PID: p.Pid, StartTime: p.StartTime})
	}
	if req.ClientInfo != nil {
		executor.ClientInfo = &journal.ClientInfo{Name: req.ClientInfo.Name}
		if req.ClientInfo.Version != nil {
			executor.ClientInfo.Version = *req.ClientInfo.Version
		}
		if req.ClientInfo.Key != nil {
			executor.ClientInfo.Key = *req.ClientInfo.Key
		}
	}
	return executor
}

func executorToAPI(engine *supervisor.Supervisor, executor *journal.Executor) Executor {
	out := Executor{
		ExecutorId:     executor.ID,
		Kind:           ExecutorKind(executor.Kind),
		Server:         executor.Server,
		UpstreamUrl:    executor.UpstreamURL,
		UpstreamSha256: executor.UpstreamSHA256,
		Cwd:            executor.Cwd,
		PidChain:       make([]ProcessIdentity, len(executor.PIDChain)),
		CaptureGroup:   executor.CaptureGroup,
		RunId:          executor.RunID,
		Attached:       engine.Liveness(executor.ID) == supervisor.LivenessLive,
		RegisteredAt:   executor.RegisteredAt,
	}
	if executor.UpstreamArgv != nil {
		out.UpstreamArgv = &executor.UpstreamArgv
	}
	for i, p := range executor.PIDChain {
		out.PidChain[i] = ProcessIdentity{Pid: p.PID, StartTime: p.StartTime}
	}
	if info := executor.ClientInfo; info != nil {
		out.ClientInfo = &ClientInfo{Name: info.Name}
		if info.Version != "" {
			out.ClientInfo.Version = &info.Version
		}
		if info.Key != "" {
			out.ClientInfo.Key = &info.Key
		}
	}
	return out
}
