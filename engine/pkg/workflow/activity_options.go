package workflow

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	ActivityExecutionTargetLocal  = "local"
	ActivityExecutionTargetRemote = "remote"
)

// MaxLostLeaseReruns is how many times a local or remote task may be claimed past
// its attempt budget. Those extra claims re-run an attempt whose lease expired,
// usually because its worker crashed, so an activity still runs at least once
// across a crash. The bound stops a handler that kills its process from
// crash-looping every worker: the claim after it fails the task with
// ActivityLeaseExpiredErrorCode.
const MaxLostLeaseReruns = 2

// ActivityLeaseExpiredErrorCode is the error code of a task failed past MaxLostLeaseReruns.
const ActivityLeaseExpiredErrorCode = "activity_lease_expired"

type RetryPolicy struct {
	MaxAttempts       int
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	BackoffMultiplier float64
}

type ActivityOptions struct {
	RetryPolicy     *RetryPolicy
	ExecutionTarget string
	// StartToCloseTimeout bounds one attempt of a local activity. When it passes,
	// the handler's context is cancelled and the attempt fails with code
	// activity_timeout; the retry policy decides whether another attempt runs.
	// The worker does not wait for a handler that ignores its context.
	// Zero means no timeout. Remote activities do not support it yet.
	StartToCloseTimeout time.Duration
}

type NormalizedActivityOptions struct {
	MaxAttempts           int32
	InitialBackoffMS      *int64
	MaxBackoffMS          *int64
	BackoffMultiplier     *float64
	ExecutionTarget       string
	StartToCloseTimeoutMS *int64
}

type nonRetryableError struct {
	cause error
}

func (e *nonRetryableError) Error() string {
	if e == nil || e.cause == nil {
		return "workflow: non-retryable activity error"
	}
	return e.cause.Error()
}

func (e *nonRetryableError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func NonRetryableError(err error) error {
	if err == nil {
		return nil
	}
	return &nonRetryableError{cause: err}
}

func IsNonRetryable(err error) bool {
	var target *nonRetryableError
	return errors.As(err, &target)
}

func NormalizeActivityOptions(opts ActivityOptions) (NormalizedActivityOptions, error) {
	executionTarget, err := normalizeExecutionTarget(opts.ExecutionTarget)
	if err != nil {
		return NormalizedActivityOptions{}, err
	}

	normalized := NormalizedActivityOptions{
		MaxAttempts:     1,
		ExecutionTarget: executionTarget,
	}
	if opts.StartToCloseTimeout != 0 {
		timeoutMS := opts.StartToCloseTimeout.Milliseconds()
		if timeoutMS < 1 {
			return NormalizedActivityOptions{}, errors.New("workflow: start_to_close_timeout must be at least 1ms")
		}
		if executionTarget == ActivityExecutionTargetRemote {
			return NormalizedActivityOptions{}, errors.New("workflow: start_to_close_timeout applies only to local activities")
		}
		normalized.StartToCloseTimeoutMS = &timeoutMS
	}
	if opts.RetryPolicy == nil {
		return normalized, nil
	}

	policy := opts.RetryPolicy
	if policy.MaxAttempts < 1 {
		return NormalizedActivityOptions{}, fmt.Errorf("workflow: retry policy max_attempts must be >= 1")
	}

	normalized.MaxAttempts = int32(policy.MaxAttempts)
	if policy.MaxAttempts == 1 {
		return normalized, nil
	}

	initialBackoffMS := policy.InitialBackoff.Milliseconds()
	if initialBackoffMS < 1 {
		return NormalizedActivityOptions{}, fmt.Errorf("workflow: retry policy initial_backoff must be at least 1ms")
	}

	maxBackoffMS := policy.MaxBackoff.Milliseconds()
	if maxBackoffMS < initialBackoffMS {
		return NormalizedActivityOptions{}, fmt.Errorf("workflow: retry policy max_backoff must be >= initial_backoff")
	}

	if policy.BackoffMultiplier < 1.0 {
		return NormalizedActivityOptions{}, fmt.Errorf("workflow: retry policy backoff_multiplier must be >= 1.0")
	}

	normalized.InitialBackoffMS = &initialBackoffMS
	normalized.MaxBackoffMS = &maxBackoffMS
	multiplier := policy.BackoffMultiplier
	normalized.BackoffMultiplier = &multiplier
	return normalized, nil
}

func normalizeExecutionTarget(target string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(target))
	if normalized == "" {
		return ActivityExecutionTargetLocal, nil
	}
	switch normalized {
	case ActivityExecutionTargetLocal, ActivityExecutionTargetRemote:
		return normalized, nil
	default:
		return "", fmt.Errorf("workflow: activity execution_target must be %q or %q", ActivityExecutionTargetLocal, ActivityExecutionTargetRemote)
	}
}

func ComputeActivityRetryDelayMS(
	attemptCount int32,
	initialBackoffMS *int64,
	maxBackoffMS *int64,
	backoffMultiplier *float64,
) (int64, error) {
	if attemptCount < 1 {
		return 0, fmt.Errorf("workflow: activity retry attempt_count must be >= 1")
	}
	if initialBackoffMS == nil || maxBackoffMS == nil || backoffMultiplier == nil {
		return 0, fmt.Errorf("workflow: activity retry policy fields are required")
	}

	exponent := float64(attemptCount - 1)
	rawDelayMS := float64(*initialBackoffMS) * math.Pow(*backoffMultiplier, exponent)
	if maxBackoff := float64(*maxBackoffMS); rawDelayMS > maxBackoff {
		rawDelayMS = maxBackoff
	}
	return int64(math.Ceil(rawDelayMS)), nil
}
