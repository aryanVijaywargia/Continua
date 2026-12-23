import type { Run, RunDetail, RunStatus, RunStep } from '../../api/client';
import { calculateDuration } from '../../utils/format';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import { ENGINE_RUNS_POLL_MS } from '../engineRuns/engineRunsView';

export type RunsTab = 'all' | RunStatus;

export const RUN_TABS: ReadonlyArray<{ id: RunsTab; label: string }> = [
  { id: 'all', label: 'All' },
  { id: 'armed', label: 'Armed' },
  { id: 'open', label: 'Running' },
  { id: 'waiting_gate', label: 'Waiting' },
  { id: 'inactive', label: 'Inactive' },
  { id: 'completed', label: 'Completed' },
  { id: 'failed', label: 'Failed' },
  { id: 'cancelled', label: 'Cancelled' },
];

export const RUN_ORIGIN_LABELS: Record<Run['origin'], string> = {
  gateway: 'Gateway',
  sdk: 'SDK',
};

/**
 * A step in doubt can stay so for days, and a run whose agent is gone can stay open for ever, so these
 * poll less often.
 */
const QUIET_POLL_MS = 15_000;

/** True while the step can still get its result, also after its run ended. */
export function isStepUnsettled(step: RunStep): boolean {
  return step.status === 'running' || step.status === 'in_doubt';
}

/** How often to read the run again, or false when it cannot change any more. */
export function runPollMs(run: RunDetail): number | false {
  if (run.status === 'inactive') {
    return QUIET_POLL_MS;
  }
  if (
    !run.ended_at ||
    run.steps.some((step) => step.status === 'running' || (step.kind === 'undo' && step.status === 'pending'))
  ) {
    return ENGINE_RUNS_POLL_MS;
  }
  return run.steps.some(isStepUnsettled) ? QUIET_POLL_MS : false;
}

/** The time that the run is measured up to: an inactive one stopped at its last call. */
export function runEndMs(run: Run, nowMs: number): number {
  return run.status === 'inactive' ? Date.parse(run.last_call_at ?? run.created_at) : nowMs;
}

/** When a run with its steps was last active: the last of them can have ended after it was called. */
export function lastActivityMs(run: RunDetail): number {
  return Math.max(
    Date.parse(run.last_call_at ?? run.created_at),
    ...run.steps.map((step) => (step.ended_at ? Date.parse(step.ended_at) : 0))
  );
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

const MAX_UNDO_LENGTH = 300;

/**
 * How to undo the completed write, or null for a step without a stored undo. It names the
 * tool without its arguments: they can hold secrets, and JSON.parse rounds a large number.
 */
export function runStepUndo(step: RunStep): string | null {
  const spec = step.undo_spec;
  if (!spec) {
    return null;
  }
  if (step.undo_state === 'irreversible') {
    return 'Cannot be undone';
  }
  if (!spec.args) {
    const start = step.undo_state === 'done' ? 'Undone by hand' : 'Undo by hand';
    const text = [spec.instruction, spec.reason].filter(Boolean).join(' ');
    return cutUndo(text ? `${start}: ${text}` : start);
  }
  if (step.undo_state === 'done') {
    return 'Undone'; // by the compensator, or by hand
  }
  const starts: Partial<Record<RunStep['undo_state'], string>> = {
    queued: 'Undo queued',
    failed: 'Undo failed',
  };
  return cutUndo(`${starts[step.undo_state] ?? 'Undo'}: ${spec.server}/${spec.tool}`);
}

function cutUndo(text: string): string {
  const characters = Array.from(text);
  return characters.length > MAX_UNDO_LENGTH
    ? `${characters.slice(0, MAX_UNDO_LENGTH).join('')}…`
    : text;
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

/** True for a write that ran or may have run: only that has an effect to undo. */
export function isUndoableStep(step: RunStep): boolean {
  return (
    step.effect === 'write' &&
    step.kind !== 'undo' &&
    (step.status === 'completed' || step.status === 'in_doubt' || step.status === 'running')
  );
}

/** True when a fork can replace the step's recorded result: it has one (calls/fork.go). */
export function stepHasOutcome(step: RunStep): boolean {
  return (
    step.kind !== 'undo' &&
    (step.status === 'completed' || step.status === 'replayed' || step.status === 'failed')
  );
}

/** The start of the command that starts an agent on an armed fork; the agent's command follows. */
export function forkCommandPrefix(runId: string): string {
  return `continua run --fork ${runId} -- `;
}

/** The page that shows a run and its fork side by side. */
export function compareRunsPath(sourceRunId: string, forkId: string, projectId?: string): string {
  const query = new URLSearchParams({ source: sourceRunId, fork: forkId });
  return appendProjectToPath(`/engine/runs/compare?${query}`, projectId);
}
