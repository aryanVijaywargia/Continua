import type { CodingProblem, CodingProblemKind, CodingSessionDetail } from '../../../api/coding';
import { formatDuration } from '../../../utils/format';
import { useTitleOf } from '../queries';
import { PROBLEM_NAMES } from '../words';
import { isSameStep, type StepSelection } from './selection';

const PROBLEM_TONES: Record<CodingProblemKind, string> = {
  unmarked_failure: 'bg-err',
  error: 'bg-fg-3',
  blocked: 'bg-warn',
  long_wait: 'bg-warn',
};

/** With more requests than this, the marks are on top of the numbers. */
const MAX_NUMBERED = 20;

/**
 * The whole session on one line: each request as wide as it was long, with a mark at each step
 * that is worth a look. The time between two requests is left out.
 */
export function SessionStrip({
  detail,
  onRequest,
  onProblem,
  selectedRequestId,
  step,
}: {
  detail: CodingSessionDetail;
  onRequest: (number: number) => void;
  onProblem: (problem: CodingProblem) => void;
  selectedRequestId?: string;
  step?: StepSelection;
}) {
  const titleOf = useTitleOf();
  const requests = detail.requests.filter((request) => !request.inherited);
  return (
    <div
      role="group"
      aria-label={`Requests of ${titleOf(detail.session)}, as wide as they were long`}
      className="flex h-[60px] gap-[3px] overflow-x-auto"
    >
      {requests.map((request, index) => {
        const start = Date.parse(request.started_at);
        const end =
          index + 1 < requests.length ? Date.parse(requests[index + 1].started_at) : Infinity;
        const selected = request.id === selectedRequestId;
        const problems = detail.problems.filter(({ at }) => {
          const time = Date.parse(at);
          return time >= start && time < end;
        });
        return (
          <div
            key={request.id}
            className="relative min-w-[14px]"
            style={{ flex: `${Math.max(1, request.length_ms)} 1 0` }}
          >
            <button
              type="button"
              aria-pressed={selected}
              aria-label={`Request ${request.number}, ${formatDuration(request.length_ms)}`}
              title={`Request ${request.number}: ${formatDuration(request.length_ms)}`}
              onClick={() => onRequest(request.number)}
              className={`absolute inset-0 overflow-hidden rounded-[6px] px-2.5 pb-5 pt-1.5 text-left text-xs leading-4 ${
                selected
                  ? 'bg-bar font-medium text-fg shadow-[inset_0_0_0_1px_var(--fg-3)]'
                  : 'bg-sel text-fg-2 hover:bg-bar hover:text-fg'
              }`}
            >
              {requests.length <= MAX_NUMBERED ? (
                <>
                  <span className="flex gap-2 whitespace-nowrap tabular-nums text-fg-3">
                    <span className="font-medium text-fg-2">{request.number}</span>
                    {formatDuration(request.length_ms)}
                  </span>
                  <span className="mt-0.5 block truncate">{request.prompt}</span>
                </>
              ) : null}
            </button>
            {problems.map((problem) => {
              const left =
                (100 * (Date.parse(problem.at) - start)) / Math.max(1, request.length_ms);
              const current = isSameStep(problem.step, step);
              return (
                <button
                  key={problem.step.step_id}
                  type="button"
                  tabIndex={-1}
                  aria-label={`${PROBLEM_NAMES[problem.kind]}: ${problem.title ?? 'step'}`}
                  title={`${PROBLEM_NAMES[problem.kind]}: ${problem.title ?? 'step'}`}
                  onClick={() => onProblem(problem)}
                  className="group absolute inset-y-0 w-[9px] -translate-x-[3px]"
                  style={{ left: `min(${left}%, calc(100% - 4px))` }}
                >
                  <span
                    className={`absolute bottom-0 left-[3px] w-[3px] rounded-[1px] ${PROBLEM_TONES[problem.kind]} ${
                      current ? 'h-full' : 'h-[14px] group-hover:h-full'
                    }`}
                  />
                </button>
              );
            })}
          </div>
        );
      })}
    </div>
  );
}
