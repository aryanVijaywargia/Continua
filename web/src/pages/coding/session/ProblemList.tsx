import type { CodingProblem, CodingSessionDetail } from '../../../api/coding';
import { PROBLEM_NAMES } from '../words';

const TONES: Record<CodingProblem['kind'], string> = {
  unmarked_failure: 'text-err',
  error: 'text-fg-2',
  blocked: 'text-warn',
  long_wait: 'text-warn',
};

/** Every step of the session that is worth a look, in the order of time. */
export function ProblemList({
  detail,
  onSelect,
}: {
  detail: CodingSessionDetail;
  onSelect: (problem: CodingProblem) => void;
}) {
  if (detail.problems.length === 0) {
    return (
      <p className="m-0 px-4 py-4 text-[13px] leading-5 text-fg-2">
        No failed checks, long waits or blocked calls in this session. Select a step to read it.
      </p>
    );
  }
  return (
    <section aria-labelledby="problems-title">
      <h2 id="problems-title" className="m-0 flex h-10 items-center border-b border-line px-4 text-xs font-medium text-fg">
        {detail.problem_total} to look at
      </h2>
      <ol className="m-0 list-none p-0">
        {detail.problems.map((problem) => (
          <li key={problem.step.step_id}>
            <button
              type="button"
              onClick={() => onSelect(problem)}
              className="block w-full border-b border-line px-4 py-2 text-left hover:bg-hover"
            >
              <span className={`block text-[11px] font-medium ${TONES[problem.kind]}`}>
                {PROBLEM_NAMES[problem.kind]}
              </span>
              <span className="block truncate font-mono text-xs text-fg">
                {problem.title ?? `Step ${problem.step.seq}`}
              </span>
            </button>
          </li>
        ))}
      </ol>
      {detail.problem_total > detail.problems.length ? (
        <p className="m-0 px-4 py-3 text-xs text-fg-3">
          The first {detail.problems.length} of {detail.problem_total}.
        </p>
      ) : null}
    </section>
  );
}
