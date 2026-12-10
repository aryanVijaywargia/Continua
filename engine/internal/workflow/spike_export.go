package workflow

import (
	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

// Spike only (#447, branch spike/lf-sqlite): the SQLite spike store reuses the
// deterministic replay core unchanged and owns only the commit side. These
// names expose the core; nothing on main calls them.

// SpikeDecision is the replay decision the SQLite spike commits.
type SpikeDecision = activationDecision

// Decision kinds, as strings, for the spike commit switch.
const (
	SpikeDecisionWaiting        = string(decisionWaiting)
	SpikeDecisionCompleted      = string(decisionCompleted)
	SpikeDecisionFailed         = string(decisionFailed)
	SpikeDecisionQuarantined    = string(decisionQuarantined)
	SpikeDecisionCancelled      = string(decisionCancelled)
	SpikeDecisionContinuedAsNew = string(decisionContinuedAsNew)
)

// SpikeReplay runs the production replay core over rows read from any store.
func SpikeReplay(
	definition publicworkflow.Definition,
	run *enginedb.EngineRun,
	historyRows []enginedb.EngineHistory,
	activityTasks []enginedb.EngineActivityTask,
	childWorkflows []enginedb.ListChildWorkflowOutcomesByParentRunRow,
	inboxRows []enginedb.EngineInbox,
) (SpikeDecision, error) {
	return replayDefinitionForRunWithOptions(definition, run, historyRows, activityTasks, childWorkflows, inboxRows, nil, DepthLimits{})
}
