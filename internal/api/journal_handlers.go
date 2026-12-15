package api

import "net/http"

// The engine v2 endpoints (#578): runs, the call protocol, gates, executors, policy,
// undo and payloads. The contract has them all; each answers 501 not_implemented
// until its story builds it.

// errNotImplemented is the code of the 501 that an engine v2 endpoint answers before
// it is built.
const errNotImplemented = "not_implemented"

// writeNotImplemented answers for the operation, so a client and a test can see which
// handler the route reached.
func writeNotImplemented(w http.ResponseWriter, operationID string) {
	writeError(w, http.StatusNotImplemented, errNotImplemented,
		"Engine v2 does not implement "+operationID+" yet.")
}

func (*Server) CreateRun(w http.ResponseWriter, _ *http.Request) {
	writeNotImplemented(w, "createRun")
}

func (*Server) ListRuns(w http.ResponseWriter, _ *http.Request, _ ListRunsParams) {
	writeNotImplemented(w, "listRuns")
}

func (*Server) GetRun(w http.ResponseWriter, _ *http.Request, _ RunId, _ GetRunParams) {
	writeNotImplemented(w, "getRun")
}

func (*Server) FinishRun(w http.ResponseWriter, _ *http.Request, _ RunId) {
	writeNotImplemented(w, "finishRun")
}

func (*Server) CancelRun(w http.ResponseWriter, _ *http.Request, _ RunId) {
	writeNotImplemented(w, "cancelRun")
}

func (*Server) ForkRun(w http.ResponseWriter, _ *http.Request, _ RunId) {
	writeNotImplemented(w, "forkRun")
}

func (*Server) ReleaseRun(w http.ResponseWriter, _ *http.Request, _ RunId) {
	writeNotImplemented(w, "releaseRun")
}

func (*Server) BindRun(w http.ResponseWriter, _ *http.Request, _ RunId) {
	writeNotImplemented(w, "bindRun")
}

func (*Server) PutRunToolCatalog(w http.ResponseWriter, _ *http.Request, _ RunId, _ ServerName) {
	writeNotImplemented(w, "putRunToolCatalog")
}

func (*Server) GetRunToolCatalog(w http.ResponseWriter, _ *http.Request, _ RunId, _ ServerName) {
	writeNotImplemented(w, "getRunToolCatalog")
}

func (*Server) BeginCall(w http.ResponseWriter, _ *http.Request, _ RunId) {
	writeNotImplemented(w, "beginCall")
}

func (*Server) ClaimCall(w http.ResponseWriter, _ *http.Request, _ RunId, _ StepSeq) {
	writeNotImplemented(w, "claimCall")
}

func (*Server) CompleteCall(w http.ResponseWriter, _ *http.Request, _ RunId, _ StepSeq) {
	writeNotImplemented(w, "completeCall")
}

func (*Server) AbandonCall(w http.ResponseWriter, _ *http.Request, _ RunId, _ StepSeq) {
	writeNotImplemented(w, "abandonCall")
}

func (*Server) ResolveCall(w http.ResponseWriter, _ *http.Request) {
	writeNotImplemented(w, "resolveCall")
}

func (*Server) GetUndoPlan(w http.ResponseWriter, _ *http.Request, _ RunId, _ GetUndoPlanParams) {
	writeNotImplemented(w, "getUndoPlan")
}

func (*Server) UndoRun(w http.ResponseWriter, _ *http.Request, _ RunId) {
	writeNotImplemented(w, "undoRun")
}

func (*Server) MarkUndoDone(w http.ResponseWriter, _ *http.Request, _ RunId, _ StepSeq) {
	writeNotImplemented(w, "markUndoDone")
}

func (*Server) GetPayload(w http.ResponseWriter, _ *http.Request, _ string) {
	writeNotImplemented(w, "getPayload")
}

func (*Server) ListGates(w http.ResponseWriter, _ *http.Request, _ ListGatesParams) {
	writeNotImplemented(w, "listGates")
}

func (*Server) CountGates(w http.ResponseWriter, _ *http.Request, _ CountGatesParams) {
	writeNotImplemented(w, "countGates")
}

func (*Server) GetGate(w http.ResponseWriter, _ *http.Request, _ GateId, _ GetGateParams) {
	writeNotImplemented(w, "getGate")
}

func (*Server) WaitGate(w http.ResponseWriter, _ *http.Request, _ GateId, _ WaitGateParams) {
	writeNotImplemented(w, "waitGate")
}

func (*Server) DecideGate(w http.ResponseWriter, _ *http.Request, _ GateId) {
	writeNotImplemented(w, "decideGate")
}

func (*Server) RegisterExecutor(w http.ResponseWriter, _ *http.Request) {
	writeNotImplemented(w, "registerExecutor")
}

func (*Server) GetExecutor(w http.ResponseWriter, _ *http.Request, _ ExecutorId) {
	writeNotImplemented(w, "getExecutor")
}

func (*Server) AttachExecutor(w http.ResponseWriter, _ *http.Request, _ ExecutorId) {
	writeNotImplemented(w, "attachExecutor")
}

func (*Server) PollExecutor(w http.ResponseWriter, _ *http.Request) {
	writeNotImplemented(w, "pollExecutor")
}

func (*Server) GetPolicy(w http.ResponseWriter, _ *http.Request) {
	writeNotImplemented(w, "getPolicy")
}

func (*Server) PutPolicy(w http.ResponseWriter, _ *http.Request) {
	writeNotImplemented(w, "putPolicy")
}

func (*Server) TestPolicy(w http.ResponseWriter, _ *http.Request) {
	writeNotImplemented(w, "testPolicy")
}
