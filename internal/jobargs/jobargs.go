package jobargs

import (
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// QueueMaintenance is the queue the engine retention job runs on.
const QueueMaintenance = "maintenance"

var activeUniqueStates = []rivertype.JobState{
	rivertype.JobStateAvailable,
	rivertype.JobStatePending,
	rivertype.JobStateRunning,
	rivertype.JobStateScheduled,
	rivertype.JobStateRetryable,
}

// ActiveUniqueStates returns the River job states used for active uniqueness constraints.
func ActiveUniqueStates() []rivertype.JobState {
	return append([]rivertype.JobState(nil), activeUniqueStates...)
}

// RetentionArgs contains the arguments for the engine retention maintenance job.
type RetentionArgs struct{}

// Kind returns the River job kind.
func (RetentionArgs) Kind() string {
	return "engine_retention_maintenance"
}

// InsertOpts routes retention jobs to the maintenance queue with active-state uniqueness.
func (RetentionArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: QueueMaintenance,
		UniqueOpts: river.UniqueOpts{
			ByArgs:  true,
			ByState: ActiveUniqueStates(),
		},
	}
}

// RetentionInterval is the cadence for engine retention jobs.
const RetentionInterval = 24 * time.Hour
