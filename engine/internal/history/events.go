package history

import (
	"encoding/json"

	publichistory "github.com/continua-ai/continua/engine/pkg/history"
)

const (
	EventWorkflowStarted            = publichistory.EventWorkflowStarted
	EventWorkflowCompleted          = publichistory.EventWorkflowCompleted
	EventWorkflowFailed             = publichistory.EventWorkflowFailed
	EventWorkflowCancelled          = publichistory.EventWorkflowCancelled
	EventWorkflowContinuedAsNew     = publichistory.EventWorkflowContinuedAsNew
	EventWorkflowSuspended          = publichistory.EventWorkflowSuspended
	EventWorkflowResumed            = publichistory.EventWorkflowResumed
	EventWorkflowTerminated         = publichistory.EventWorkflowTerminated
	EventWorkflowReplayMismatch     = publichistory.EventWorkflowReplayMismatch
	EventWorkflowTimeRecorded       = publichistory.EventWorkflowTimeRecorded
	EventWorkflowSideEffectRecorded = publichistory.EventWorkflowSideEffectRecorded
	EventWorkflowVersionMarker      = publichistory.EventWorkflowVersionMarker
	EventActivityScheduled          = publichistory.EventActivityScheduled
	EventActivityCompleted          = publichistory.EventActivityCompleted
	EventActivityFailed             = publichistory.EventActivityFailed
	EventActivityRetryScheduled     = publichistory.EventActivityRetryScheduled
	EventChildWorkflowScheduled     = publichistory.EventChildWorkflowScheduled
	EventChildWorkflowStarted       = publichistory.EventChildWorkflowStarted
	EventChildWorkflowCompleted     = publichistory.EventChildWorkflowCompleted
	EventChildWorkflowFailed        = publichistory.EventChildWorkflowFailed
	EventChildWorkflowCancelled     = publichistory.EventChildWorkflowCancelled
	EventChildWorkflowTerminated    = publichistory.EventChildWorkflowTerminated
	EventChildWorkflowWaitFailed    = publichistory.EventChildWorkflowWaitFailed
	EventTimerScheduled             = publichistory.EventTimerScheduled
	EventTimerFired                 = publichistory.EventTimerFired
	EventSignalReceived             = publichistory.EventSignalReceived
	EventCancelRequested            = publichistory.EventCancelRequested
	EventWaitCancelled              = publichistory.EventWaitCancelled
	EventCustomStatusUpdated        = publichistory.EventCustomStatusUpdated
)

const (
	WaitKindActivity        = publichistory.WaitKindActivity
	WaitKindTimer           = publichistory.WaitKindTimer
	WaitKindSignal          = publichistory.WaitKindSignal
	WaitKindChildWorkflow   = publichistory.WaitKindChildWorkflow
	WaitKindReplayMismatch  = publichistory.WaitKindReplayMismatch
	WaitKindEngineInvariant = publichistory.WaitKindEngineInvariant
)

type WorkflowStartedPayload = publichistory.WorkflowStartedPayload
type WorkflowCompletedPayload = publichistory.WorkflowCompletedPayload
type WorkflowFailedPayload = publichistory.WorkflowFailedPayload
type WorkflowCancelledPayload = publichistory.WorkflowCancelledPayload
type WorkflowContinuedAsNewPayload = publichistory.WorkflowContinuedAsNewPayload
type WorkflowSuspendedPayload = publichistory.WorkflowSuspendedPayload
type WorkflowResumedPayload = publichistory.WorkflowResumedPayload
type WorkflowTerminatedPayload = publichistory.WorkflowTerminatedPayload
type WorkflowReplayMismatchPayload = publichistory.WorkflowReplayMismatchPayload
type ReplayMismatchWait = publichistory.ReplayMismatchWait
type EngineInvariantWait = publichistory.EngineInvariantWait
type WorkflowTimeRecordedPayload = publichistory.WorkflowTimeRecordedPayload
type WorkflowSideEffectRecordedPayload = publichistory.WorkflowSideEffectRecordedPayload
type WorkflowVersionMarkerPayload = publichistory.WorkflowVersionMarkerPayload
type ActivityScheduledPayload = publichistory.ActivityScheduledPayload
type ActivityCompletedPayload = publichistory.ActivityCompletedPayload
type ActivityFailedPayload = publichistory.ActivityFailedPayload
type ActivityRetryScheduledPayload = publichistory.ActivityRetryScheduledPayload
type ChildWorkflowScheduledPayload = publichistory.ChildWorkflowScheduledPayload
type ChildWorkflowStartedPayload = publichistory.ChildWorkflowStartedPayload
type ChildWorkflowCompletedPayload = publichistory.ChildWorkflowCompletedPayload
type ChildWorkflowFailedPayload = publichistory.ChildWorkflowFailedPayload
type ChildWorkflowCancelledPayload = publichistory.ChildWorkflowCancelledPayload
type ChildWorkflowTerminatedPayload = publichistory.ChildWorkflowTerminatedPayload
type ChildWorkflowWaitFailedPayload = publichistory.ChildWorkflowWaitFailedPayload
type TimerScheduledPayload = publichistory.TimerScheduledPayload
type TimerFiredPayload = publichistory.TimerFiredPayload
type SignalReceivedPayload = publichistory.SignalReceivedPayload
type CancelRequestedPayload = publichistory.CancelRequestedPayload
type WaitCancelledPayload = publichistory.WaitCancelledPayload
type CustomStatusUpdatedPayload = publichistory.CustomStatusUpdatedPayload
type ActivityWait = publichistory.ActivityWait
type TimerWait = publichistory.TimerWait
type SignalWait = publichistory.SignalWait
type ChildWorkflowWait = publichistory.ChildWorkflowWait

func MarshalPayload(value any) (json.RawMessage, error) {
	return publichistory.MarshalPayload(value)
}

func UnmarshalPayload(raw []byte, out any) error {
	return publichistory.UnmarshalPayload(raw, out)
}

func DecodePayload(eventType string, raw []byte) (any, error) {
	return publichistory.DecodePayload(eventType, raw)
}

func EventKey(eventType string, payload any) string {
	return publichistory.EventKey(eventType, payload)
}
