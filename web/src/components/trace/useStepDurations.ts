import { useMemo } from 'react';
import type { Span } from '../../api/client';
import { getStepDuration, type StepDuration } from './traceSteps';

export interface StepDurations {
  byId: ReadonlyMap<string, StepDuration>;
  /** True when at least one duration is computed from timestamps. */
  anyDerived: boolean;
  /** True when every known duration is computed from timestamps. */
  allDerived: boolean;
  /** The time running steps are measured up to; null when no step is running. */
  runningUntilMs: number | null;
}

/**
 * Durations for every step, keyed by `span_id`. Open steps are measured up to
 * `nowMs`, the trace page's `traceEndMs`. For a running trace that is the time
 * of the last successful span fetch (`dataUpdatedAt`), so the values move at
 * every poll, also when the poll returns equal spans and React Query keeps the
 * same list. For a finished trace it is the end of the trace, so a step left
 * open does not grow, and no step is running.
 */
export function useStepDurations(
  spans: Span[],
  nowMs: number,
  traceRunning: boolean
): StepDurations {
  return useMemo(() => {
    const byId = new Map<string, StepDuration>();
    let derivedCount = 0;
    let knownCount = 0;
    let anyRunning = false;
    for (const span of spans) {
      const duration = getStepDuration(span, nowMs, traceRunning);
      byId.set(span.span_id, duration);
      if (duration.running) {
        anyRunning = true;
      }
      if (duration.ms !== null) {
        knownCount += 1;
        if (duration.derived) {
          derivedCount += 1;
        }
      }
    }
    return {
      byId,
      anyDerived: derivedCount > 0,
      allDerived: knownCount > 0 && derivedCount === knownCount,
      runningUntilMs: anyRunning ? nowMs : null,
    };
  }, [nowMs, spans, traceRunning]);
}
