package api

import "net/http"

// The engine v2 endpoints (#578): runs, the call protocol, gates, executors, policy,
// undo and payloads. The contract has them all; each answers 501 not_implemented
// until its story builds it.

// errNotImplemented is the code of the 501 that an engine v2 endpoint answers before
// it is built.
const errNotImplemented = "not_implemented"

func writeNotImplemented(w http.ResponseWriter) {
	writeError(w, http.StatusNotImplemented, errNotImplemented, "Engine v2 does not implement this endpoint yet.")
}

func (*Server) CreateRun(w http.ResponseWriter, _ *http.Request) { writeNotImplemented(w) }

func (*Server) ListRuns(w http.ResponseWriter, _ *http.Request, _ ListRunsParams) {
	writeNotImplemented(w)
}

func (*Server) GetRun(w http.ResponseWriter, _ *http.Request, _ RunId, _ GetRunParams) {
	writeNotImplemented(w)
}

func (*Server) FinishRun(w http.ResponseWriter, _ *http.Request, _ RunId) { writeNotImplemented(w) }

func (*Server) CancelRun(w http.ResponseWriter, _ *http.Request, _ RunId) { writeNotImplemented(w) }

func (*Server) ForkRun(w http.ResponseWriter, _ *http.Request, _ RunId) { writeNotImplemented(w) }

func (*Server) ReleaseRun(w http.ResponseWriter, _ *http.Request, _ RunId) { writeNotImplemented(w) }

func (*Server) BeginCall(w http.ResponseWriter, _ *http.Request, _ RunId) { writeNotImplemented(w) }

func (*Server) CompleteCall(w http.ResponseWriter, _ *http.Request, _ RunId, _ StepSeq) {
	writeNotImplemented(w)
}

func (*Server) AbandonCall(w http.ResponseWriter, _ *http.Request, _ RunId, _ StepSeq) {
	writeNotImplemented(w)
}

func (*Server) ResolveCall(w http.ResponseWriter, _ *http.Request) { writeNotImplemented(w) }

func (*Server) UndoRun(w http.ResponseWriter, _ *http.Request, _ RunId) { writeNotImplemented(w) }

func (*Server) MarkUndoDone(w http.ResponseWriter, _ *http.Request, _ RunId, _ StepSeq) {
	writeNotImplemented(w)
}

func (*Server) GetPayload(w http.ResponseWriter, _ *http.Request, _ string) { writeNotImplemented(w) }

func (*Server) ListGates(w http.ResponseWriter, _ *http.Request, _ ListGatesParams) {
	writeNotImplemented(w)
}

func (*Server) CountGates(w http.ResponseWriter, _ *http.Request, _ CountGatesParams) {
	writeNotImplemented(w)
}

func (*Server) GetGate(w http.ResponseWriter, _ *http.Request, _ GateId, _ GetGateParams) {
	writeNotImplemented(w)
}

func (*Server) WaitGate(w http.ResponseWriter, _ *http.Request, _ GateId, _ WaitGateParams) {
	writeNotImplemented(w)
}

func (*Server) DecideGate(w http.ResponseWriter, _ *http.Request, _ GateId) { writeNotImplemented(w) }

func (*Server) RegisterExecutor(w http.ResponseWriter, _ *http.Request) { writeNotImplemented(w) }

func (*Server) AttachExecutor(w http.ResponseWriter, _ *http.Request, _ string) {
	writeNotImplemented(w)
}

func (*Server) PollExecutor(w http.ResponseWriter, _ *http.Request) { writeNotImplemented(w) }

func (*Server) GetPolicy(w http.ResponseWriter, _ *http.Request) { writeNotImplemented(w) }

func (*Server) PutPolicy(w http.ResponseWriter, _ *http.Request) { writeNotImplemented(w) }

func (*Server) TestPolicy(w http.ResponseWriter, _ *http.Request) { writeNotImplemented(w) }
