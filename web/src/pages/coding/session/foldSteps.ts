import type { CodingStep } from '../../../api/coding';

export type StepGroup =
  | { kind: 'step'; step: CodingStep }
  | { kind: 'folded'; steps: CodingStep[]; summary: string }
  | { kind: 'silent'; step: CodingStep };

/** A tool call with nothing to look at: no problem, no check, no subagent, and it has ended. */
const isQuiet = (step: CodingStep) =>
  step.kind === 'TOOL' &&
  step.mark === 'ok' &&
  !step.check &&
  !step.problem &&
  !step.started_subagent_id;

/** An answer that only called tools. */
const isSilent = (step: CodingStep) => step.kind === 'LLM' && !step.title && !step.has_output;

/**
 * Puts two or more quiet tool calls in a row into one line, such as "Read ×5, Edit ×2", with the
 * silent answers between them. The other silent answers are groups of their own, to leave out.
 */
export function foldSteps(steps: readonly CodingStep[]): StepGroup[] {
  const groups: StepGroup[] = [];
  let run: CodingStep[] = [];
  const close = () => {
    const tools = run.filter(isQuiet);
    if (tools.length > 1) {
      groups.push({ kind: 'folded', steps: run, summary: summarize(tools) });
    } else {
      for (const step of run) {
        groups.push(isQuiet(step) ? { kind: 'step', step } : { kind: 'silent', step });
      }
    }
    run = [];
  };
  for (const step of steps) {
    if (isQuiet(step) || isSilent(step)) {
      run.push(step);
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
