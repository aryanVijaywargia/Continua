import { describe, expect, it } from 'vitest';
import type { Gate, RunDetail, RunStep } from '../../api/client';
import { compareRuns, replayedCost, runRelation, type CompareRow } from './compareRuns';

const SOURCE_ID = 'source';
const FORK_ID = 'fork';

/** A step of the call `name`, such as "merge(1)#2": its step key, whose arguments are "1". */
function step(runId: string, seq: number, name: string, overrides: Partial<RunStep> = {}): RunStep {
  return {
    run_id: runId,
    seq,
    step_key: name,
    args_hash: name.slice(0, name.lastIndexOf('#')),
    kind: 'mcp',
    effect: 'write',
    status: 'completed',
    is_error: false,
    attempt: 1,
    diverged: false,
    undo_state: 'none',
    span_id: `${runId}-${seq}`,
    ...overrides,
  };
}

function run(id: string, steps: RunStep[], overrides: Partial<RunDetail> = {}): RunDetail {
  return {
    id,
    project_id: 'project',
    origin: 'gateway',
    name: 'agent',
    status: 'completed',
    mode: 'live',
    replay_released: false,
    trace_id: `trace-${id}`,
    created_at: '2026-12-16T10:00:00.000Z',
    updated_at: '2026-12-16T10:00:00.000Z',
    ended_at: '2026-12-16T10:01:00.000Z',
    steps,
    gates: [],
    ...overrides,
  };
}

const RUNNING = { status: 'open', ended_at: undefined } as const;

function source(names: string[], overrides: Partial<RunDetail> = {}): RunDetail {
  return run(
    SOURCE_ID,
    names.map((name, index) => step(SOURCE_ID, index + 1, name)),
    overrides
  );
}

function fork(steps: RunStep[], overrides: Partial<RunDetail> = {}): RunDetail {
  return run(FORK_ID, steps, { mode: 'replay', source_run_id: SOURCE_ID, ...overrides });
}

/** A fork step that served the recorded step sourceSeq. */
function replayed(seq: number, name: string, sourceSeq: number, overrides: Partial<RunStep> = {}) {
  return step(FORK_ID, seq, name, {
    status: 'replayed',
    source: { run_id: SOURCE_ID, seq: sourceSeq },
    ...overrides,
  });
}

const live = (seq: number, name: string, overrides: Partial<RunStep> = {}) =>
  step(FORK_ID, seq, name, overrides);

const divergenceGate = (seq: number, overrides: Partial<Gate> = {}): Gate => ({
  id: 'gate',
  kind: 'divergence',
  status: 'pending',
  run_id: FORK_ID,
  seq,
  origin_run_id: FORK_ID,
  on_timeout: 'deny',
  requested_at: '2026-12-16T10:02:00.000Z',
  expires_at: '2026-12-17T10:02:00.000Z',
  ...overrides,
});

/** "1:2" for source step 1 beside fork step 2, with "moved" and the divergence after it. */
const show = (rows: CompareRow[]) =>
  rows.map((row) =>
    [
      `${row.source?.seq ?? '-'}:${row.fork?.seq ?? '-'}`,
      ...(row.moved ? ['moved'] : []),
      ...(row.divergence ? [row.divergence] : []),
    ].join(' ')
  );

describe('compareRuns', () => {
  it('aligns the replayed steps and the live steps with the same key', () => {
    const rows = compareRuns(
      source(['get(1)#1', 'merge(1)#1', 'close(1)#1']),
      fork([replayed(1, 'get(1)#1', 1), replayed(2, 'merge(1)#1', 2), live(3, 'close(1)#1')])
    );

    expect(show(rows)).toEqual(['1:1', '2:2', '3:3']);
  });

  it('marks an extra call and a missing call of an ended fork', () => {
    const rows = compareRuns(
      source(['get(1)#1', 'merge(1)#1', 'close(1)#1']),
      fork([replayed(1, 'get(1)#1', 1), live(2, 'comment(1)#1'), live(3, 'close(1)#1')])
    );

    expect(show(rows)).toEqual(['1:1', '-:2 only_fork', '2:- only_source', '3:3']);
  });

  it('does not call a step missing while the fork runs', () => {
    const recorded = source(['get(1)#1', 'merge(1)#1', 'close(1)#1']);
    const steps = [replayed(1, 'get(1)#1', 1), replayed(2, 'close(1)#1', 3)];

    expect(show(compareRuns(recorded, fork(steps, RUNNING)))).toEqual(['1:1', '2:-', '3:2']);
    expect(show(compareRuns(recorded, fork(steps)))).toEqual(['1:1', '2:- only_source', '3:2']);
  });

  it('keeps the order of the fork and marks a call that moved, which is no divergence', () => {
    const rows = compareRuns(
      source(['a(1)#1', 'b(1)#1', 'c(1)#1']),
      fork([replayed(1, 'c(1)#1', 3), replayed(2, 'a(1)#1', 1), replayed(3, 'b(1)#1', 2)])
    );

    expect(show(rows)).toEqual(['3:1', '1:2 moved', '2:3 moved']);
  });

  it('pairs each repeat of a call once', () => {
    const rows = compareRuns(
      source(['poll(1)#1', 'poll(1)#2', 'poll(1)#3']),
      fork([replayed(1, 'poll(1)#1', 1), live(2, 'poll(1)#2')])
    );

    expect(show(rows)).toEqual(['1:1', '2:2', '3:- only_source']);
  });

  it('pairs repeats whose numbers shifted because a call never ran', () => {
    const recorded = source(['poll(1)#1', 'poll(1)#2', 'poll(1)#3']);
    recorded.steps[0].status = 'abandoned';

    // The first call of the fork gets the first recorded result, which is number 2.
    const rows = compareRuns(recorded, fork([replayed(1, 'poll(1)#1', 2), live(2, 'poll(1)#2')]));

    expect(show(rows)).toEqual(['1:-', '2:1', '3:2']);
  });

  it('puts a call beside the recorded step that a decision picked for it', () => {
    const rows = compareRuns(
      source(['mail(a)#1', 'mail(b)#1']),
      fork([replayed(1, 'mail(c)#1', 2, { diverged: true }), live(2, 'mail(a)#1')], {
        gates: [divergenceGate(1, { status: 'consumed' })],
      })
    );

    expect(show(rows)).toEqual(['2:1 gate', '1:2 moved']);
  });

  it.each([
    ['a divergence gate', { status: 'awaiting_gate', diverged: true }, [divergenceGate(2)], 'gate'],
    ['a read that missed the replay set', { effect: 'read', diverged: true }, [], 'missed'],
    ['a model call that missed the replay set', { kind: 'model', diverged: true }, [], 'missed'],
    ['other arguments of the same step', { step_key: 'b(1)#1' }, [], 'arguments'],
    ['a later pass with other arguments', { step_key: 'b(1)#1', args_hash: 'b(1)', diverged: true, resumed: true }, [], 'arguments'],
    ['a read that a later pass ran again with other arguments', { step_key: 'b(1)#1', effect: 'read', diverged: true, attempt: 2 }, [], 'arguments'],
  ] as const)('marks %s', (_name, overrides, gates, divergence) => {
    const rows = compareRuns(
      source(['a(1)#1', 'b(1)#1']),
      fork([replayed(1, 'a(1)#1', 1), live(2, 'b(2)#1', overrides)], { ...RUNNING, gates: [...gates] })
    );

    expect(rows.find((row) => row.divergence)?.fork?.seq).toBe(2);
    expect(rows.find((row) => row.divergence)?.divergence).toBe(divergence);
  });

  it('compares a read that a later pass ran again with the source run, not with that pass', () => {
    const read = { step_name: 'load', kind: 'step', effect: 'read' } as const;
    const recorded = run(SOURCE_ID, [step(SOURCE_ID, 1, 'load#1', { ...read, args_hash: 'x1' })]);
    // Pass 1 called load with x2 and died. Pass 2 called it with x1, as the source run did.
    const again = { ...read, args_hash: 'x1', attempt: 2, diverged: true, resumed: false };

    expect(show(compareRuns(recorded, fork([live(1, 'load#1', again)])))).toEqual(['1:1']);
    expect(
      show(compareRuns(recorded, fork([live(1, 'load#1', { ...again, args_hash: 'x3' })])))
    ).toEqual(['1:1 arguments']);
  });

  it('does not take an approval gate, or an in_doubt gate, for a divergence', () => {
    const rows = compareRuns(
      source(['a(1)#1', 'b(1)#1']),
      fork([live(1, 'a(1)#1'), live(2, 'b(1)#1')], {
        gates: [divergenceGate(1, { kind: 'approval' }), divergenceGate(2, { kind: 'in_doubt' })],
      })
    );

    expect(show(rows)).toEqual(['1:1', '2:2']);
  });

  it('ignores calls that never went upstream, and compensations', () => {
    const recorded = source(['a(1)#1', 'b(1)#1', 'undo a#1']);
    recorded.steps[1].status = 'superseded';
    recorded.steps[2].kind = 'undo';

    const rows = compareRuns(
      recorded,
      fork([replayed(1, 'a(1)#1', 1), live(2, 'c(1)#1', { status: 'abandoned', diverged: true })])
    );

    expect(show(rows)).toEqual(['1:1', '-:2', '2:-', '3:-']);
  });

  it('marks a call that only the fork made, also while the source run is open', () => {
    const steps = [replayed(1, 'a(1)#1', 1), live(2, 'b(1)#1')];
    const extra = ['1:1', '-:2 only_fork'];

    expect(show(compareRuns(source(['a(1)#1'], RUNNING), fork(steps)))).toEqual(extra);
    expect(show(compareRuns(source(['a(1)#1'], RUNNING), fork(steps, RUNNING)))).toEqual(extra);
    expect(show(compareRuns(source(['a(1)#1', 'c(1)#1'], RUNNING), fork(steps, RUNNING)))).toEqual([
      ...extra,
      '2:-',
    ]);
  });

  it('gives every step of both runs exactly one row, in the order of the fork', () => {
    let seed = 1;
    const random = (n: number) => {
      seed = (seed * 48271) % 2147483647;
      return seed % n;
    };
    const statuses = ['completed', 'failed', 'abandoned', 'superseded', 'awaiting_gate'] as const;
    const randomSteps = (runId: string, sourceLength = 0) =>
      Array.from({ length: random(12) }, (_, index) =>
        step(runId, index + 1, `call(${random(3)})#${random(4) + 1}`, {
          kind: random(8) === 0 ? 'undo' : 'mcp',
          status: statuses[random(statuses.length)],
          diverged: random(4) === 0,
          // Also a seq that another step served, and one that the source run does not have.
          ...(sourceLength && random(2)
            ? { source: { run_id: SOURCE_ID, seq: random(sourceLength + 2) + 1 } }
            : {}),
        })
      );

    for (let round = 0; round < 1000; round++) {
      const recorded = run(SOURCE_ID, randomSteps(SOURCE_ID), random(2) ? RUNNING : {});
      const made = fork(randomSteps(FORK_ID, recorded.steps.length), random(2) ? RUNNING : {});
      const rows = compareRuns(recorded, made);

      expect(rows.flatMap((row) => row.fork ?? [])).toEqual(made.steps);
      expect(
        rows.flatMap((row) => row.source ?? []).sort((a, b) => a.seq - b.seq)
      ).toEqual(recorded.steps);
    }
  });

  it('aligns every step of a long run', () => {
    const names = Array.from({ length: 5000 }, (_, index) => `poll(${index % 7})#${Math.floor(index / 7) + 1}`);
    const rows = compareRuns(
      source(names),
      fork(names.map((name, index) => (index < 4000 ? replayed(index + 1, name, index + 1) : live(index + 1, name))))
    );

    expect(rows).toHaveLength(5000);
    expect(rows.some((row) => row.divergence || row.moved || !row.source || !row.fork)).toBe(false);
  });
});

describe('replayedCost', () => {
  const steps = [replayed(1, 'a(1)#1', 1), replayed(2, 'b(1)#1', 2), live(3, 'c(1)#1')];

  it('adds up what the spans of the replayed steps recorded', () => {
    const costs = new Map([['fork-1', 0], ['fork-2', 0], ['fork-3', 0.4]]);
    expect(replayedCost(fork(steps), costs)).toBe(0);
    expect(replayedCost(fork(steps), new Map(costs).set('fork-2', 0.25))).toBe(0.25);
  });

  it('is not known when a span has no cost', () => {
    expect(replayedCost(fork(steps), new Map([['fork-1', 0]]))).toBeUndefined();
  });
});

describe('runRelation', () => {
  it.each([
    ['its source run', fork([]), SOURCE_ID, 'fork'],
    ['no source in the URL', fork([]), undefined, 'fork'],
    ['another run', fork([]), 'other', 'other_source'],
    ['a live run', source([]), 'other', 'not_a_fork'],
    ['a deleted source run', fork([], { source_run_id: undefined }), SOURCE_ID, 'source_deleted'],
  ] as const)('of a fork and %s', (_name, forkRun, sourceId, relation) => {
    expect(runRelation(forkRun, sourceId)).toBe(relation);
  });
});
