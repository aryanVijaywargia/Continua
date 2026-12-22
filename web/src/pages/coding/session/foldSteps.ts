import type { CodingStep } from '../../../api/coding';
import { problemOf } from '../words';

export type StepGroup =
  | { kind: 'step'; step: CodingStep }
  | { kind: 'folded'; steps: CodingStep[]; summary: string };

/** A tool call with nothing to look at: no problem, no check, no subagent, and it has ended. */
const isQuiet = (step: CodingStep) =>
  step.kind === 'TOOL' &&
  step.mark === 'ok' &&
  !step.check &&
  !step.started_subagent_id &&
  problemOf(step) === null;

/** Puts two or more quiet tool calls in a row into one line, such as "Read ×5, Edit ×2". */
export function foldSteps(steps: readonly CodingStep[]): StepGroup[] {
  const groups: StepGroup[] = [];
  let quiet: CodingStep[] = [];
  const close = () => {
    if (quiet.length > 1) {
      groups.push({ kind: 'folded', steps: quiet, summary: summarize(quiet) });
    } else {
      groups.push(...quiet.map((step) => ({ kind: 'step' as const, step })));
    }
    quiet = [];
  };
  for (const step of steps) {
    if (isQuiet(step)) {
      quiet.push(step);
    } else {
      close();
      groups.push({ kind: 'step', step });
    }
  }
  close();
  return groups;
}

function summarize(steps: readonly CodingStep[]): string {
  const counts = new Map<string, number>();
  for (const { name } of steps) counts.set(name, (counts.get(name) ?? 0) + 1);
  return [...counts].map(([name, count]) => (count > 1 ? `${name} ×${count}` : name)).join(', ');
}
