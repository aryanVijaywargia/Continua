import type { Run, RunDetail, RunStatus, RunStep } from '../../api/client';
import { calculateDuration } from '../../utils/format';

export type RunsTab = 'all' | RunStatus;

export const RUN_TABS: ReadonlyArray<{ id: RunsTab; label: string }> = [
  { id: 'all', label: 'All' },
  { id: 'open', label: 'Running' },
  { id: 'waiting_gate', label: 'Waiting' },
  { id: 'completed', label: 'Completed' },
  { id: 'failed', label: 'Failed' },
  { id: 'cancelled', label: 'Cancelled' },
];

export const RUN_ORIGIN_LABELS: Record<Run['origin'], string> = {
  gateway: 'Gateway',
  sdk: 'SDK',
};

/** True while the run can change: it goes on, or a call that it made still runs. */
export function isRunLive(run: RunDetail): boolean {
  return !run.ended_at || run.steps.some((step) => step.status === 'running');
}

/** "github/merge_pull_request" for a tool call, or the name that the program gave the step. */
export function runStepName(step: RunStep): string {
  if (step.step_name) {
    return step.step_name;
  }
  if (!step.tool) {
    return step.step_key;
  }
  return step.server ? `${step.server}/${step.tool}` : step.tool;
}

/**
 * How long the step ran: up to `nowMs` while it runs. A step in doubt has no duration,
 * because nobody knows when, or if, its call ended.
 */
export function runStepDurationMs(step: RunStep, nowMs: number): number | null {
  return step.ended_at || step.status === 'running'
    ? calculateDuration(step.started_at, step.ended_at, nowMs)
    : null;
}
