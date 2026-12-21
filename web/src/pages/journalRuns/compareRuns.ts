import type { RunDetail, RunStep } from '../../api/client';

/**
 * Why a row of the comparison is a divergence: the agent of the fork did something else than
 * the agent of the source run.
 *
 * - `gate`: a write of the replay without a recorded result in the replay set. The source run
 *   can have the call: in doubt, or after the steps that the fork replays.
 * - `missed`: a read or a model call that the replay set does not have; it ran live.
 * - `arguments`: the same step, or the recorded step that a decision picked, with other
 *   arguments.
 * - `only_fork`: a call after the replay that the source run did not make, or has not made while
 *   it is open. Most runs never end (only `continua run` finishes its run), so this cannot wait.
 * - `only_source`: the fork ended without this call of the source run.
 */
export type Divergence = 'gate' | 'missed' | 'arguments' | 'only_fork' | 'only_source';

/** One line of the comparison: a step of each run, or a step that only one run has. */
export interface CompareRow {
  source?: RunStep;
  fork?: RunStep;
  divergence?: Divergence;
  /** The fork made this call after a call that comes later in the source run. */
  moved: boolean;
}

export type RunRelation = 'fork' | 'not_a_fork' | 'other_source' | 'source_deleted';

/** Whether `fork` can be compared with the run `sourceId`; absent means its own source run. */
export function runRelation(fork: RunDetail, sourceId: string | undefined): RunRelation {
  if (fork.mode !== 'replay') {
    return 'not_a_fork';
  }
  if (!fork.source_run_id) {
    return 'source_deleted';
  }
  return sourceId === undefined || sourceId === fork.source_run_id ? 'fork' : 'other_source';
}

/** False for a call that never went upstream, and for a compensation, which no agent calls. */
export function isAgentCall(step: RunStep): boolean {
  return step.status !== 'abandoned' && step.status !== 'superseded' && step.kind !== 'undo';
}

/** The step key without its `#n`: calls with the same one are the same call, made again. */
function callKey(step: RunStep): string {
  return step.step_key.slice(0, step.step_key.lastIndexOf('#'));
}

/**
 * The source step of each fork step that has one, by the seq of the fork step. The recorded
 * step that the fork step served comes first: that is a fact, also when a decision picked a
 * step with another key. The other steps pair by `step_key`, and then by the call alone: a call
 * that never ran takes a number too, so the numbers of the two runs can shift.
 */
function pairSteps(source: RunDetail, fork: RunDetail): Map<number, RunStep> {
  const unused = new Map(source.steps.map((step) => [step.seq, step]));
  const pairs = new Map<number, RunStep>();
  const pair = (forkStep: RunStep, sourceStep: RunStep | undefined) => {
    if (sourceStep) {
      pairs.set(forkStep.seq, sourceStep);
      unused.delete(sourceStep.seq);
    }
  };
  for (const step of fork.steps) {
    if (step.source?.run_id === source.id) {
      pair(step, unused.get(step.source.seq));
    }
  }
  for (const keyOf of [(step: RunStep) => step.step_key, callKey]) {
    const byKey = new Map<string, RunStep[]>();
    for (const step of [...unused.values()].filter(isAgentCall)) {
      const key = keyOf(step);
      const same = byKey.get(key);
      if (same) {
        same.push(step);
      } else {
        byKey.set(key, [step]);
      }
    }
    for (const step of fork.steps) {
      if (!pairs.has(step.seq) && isAgentCall(step)) {
        pair(step, byKey.get(keyOf(step))?.shift());
      }
    }
  }
  return pairs;
}

/**
 * The steps of a run and its fork, side by side. The rows follow the order of the fork. A step
 * that only the source run has comes before the next step that follows it in the source run.
 */
export function compareRuns(source: RunDetail, fork: RunDetail): CompareRow[] {
  const pairs = pairSteps(source, fork);
  const paired = new Set([...pairs.values()].map((step) => step.seq));
  const onlySource = source.steps.filter((step) => !paired.has(step.seq));
  const divergenceGates = new Set(
    fork.gates.filter((gate) => gate.kind === 'divergence').map((gate) => gate.seq)
  );

  const divergenceOf = (step: RunStep, sourceStep?: RunStep): Divergence | undefined => {
    if (divergenceGates.has(step.seq)) {
      return 'gate';
    }
    // On a step that a later pass of the fork ran again, the flag compares that pass with the
    // one before it, and not with the source run: only the arguments count.
    const ranAgain = step.attempt > 1 && !step.resumed;
    if (step.diverged && !ranAgain && isAgentCall(step)) {
      // On a resumed step the flag says that a later pass of the fork changed the arguments.
      return step.resumed ? 'arguments' : 'missed';
    }
    if (sourceStep) {
      return step.args_hash === sourceStep.args_hash ? undefined : 'arguments';
    }
    return isAgentCall(step) ? 'only_fork' : undefined;
  };

  const rows: CompareRow[] = [];
  let next = 0;
  const addOnlySourceBefore = (seq: number) => {
    for (; next < onlySource.length && onlySource[next].seq < seq; next++) {
      const step = onlySource[next];
      // The fork can still make the call until it ends.
      const missing = Boolean(fork.ended_at) && isAgentCall(step);
      rows.push({ source: step, moved: false, divergence: missing ? 'only_source' : undefined });
    }
  };
  let lastSourceSeq = 0;
  for (const step of fork.steps) {
    const sourceStep = pairs.get(step.seq);
    if (sourceStep) {
      addOnlySourceBefore(sourceStep.seq);
    }
    rows.push({
      source: sourceStep,
      fork: step,
      divergence: divergenceOf(step, sourceStep),
      moved: sourceStep !== undefined && sourceStep.seq < lastSourceSeq,
    });
    lastSourceSeq = Math.max(lastSourceSeq, sourceStep?.seq ?? 0);
  }
  addOnlySourceBefore(Infinity);
  return rows;
}

/**
 * The cost that the replayed steps of the fork added, from the spans of its trace, or undefined
 * when a span of one of them has no cost, or did not load.
 */
export function replayedCost(
  fork: RunDetail,
  costs: ReadonlyMap<string, number>
): number | undefined {
  let total = 0;
  for (const step of fork.steps.filter((candidate) => candidate.source)) {
    const cost = costs.get(step.span_id);
    if (cost === undefined) {
      return undefined;
    }
    total += cost;
  }
  return total;
}
