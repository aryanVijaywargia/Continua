import type { CodingMatch, CodingSession } from '../../../api/coding';
import { MatchText } from '../parts';
import { useCodingMatches } from '../queries';
import { matchName, plural } from '../words';
import { isSameStep, type SessionView } from './selection';
import { useKeptInView } from './useKeptInView';

/** The places of a text in the session, in the order of time. */
export function MatchList({
  onSelect,
  q,
  session,
  view: { request, step },
}: {
  onSelect: (match: CodingMatch) => void;
  q: string;
  session: CodingSession;
  view: SessionView;
}) {
  const { data, error } = useCodingMatches(session.id, q, session.last_activity_at);
  const matches = data?.matches ?? [];
  /** The input and the output of the open step are both open. */
  const isOpen = (match: CodingMatch) =>
    match.step ? isSameStep(match.step, step) : !step && match.request_number === request?.number;
  const selected = matches.findIndex(isOpen);
  const selectedRef = useKeptInView<HTMLButtonElement>(
    selected < 0 ? undefined : `${q} ${selected}`
  );
  return (
    <section aria-label="Places with the text">
      <p role="status" className="m-0 border-b border-line px-4 py-2 text-xs text-fg-2">
        {error
          ? `Could not search: ${error.message}`
          : !data
            ? 'Searching'
            : data.total > matches.length
              ? `The first ${matches.length} of ${data.total} places. A longer text finds fewer.`
              : data.total > 0
                ? plural(data.total, 'place')
                : 'Not found. What is copied from an earlier session is found there.'}
      </p>
      <ol className="m-0 list-none p-0">
        {matches.map((match, index) => (
          <li key={`${match.in} ${match.step?.step_id ?? match.request_number}`}>
            <button
              ref={index === selected ? selectedRef : undefined}
              type="button"
              aria-current={isOpen(match) ? 'true' : undefined}
              onClick={() => onSelect(match)}
              className="block w-full border-b border-line px-4 py-2 text-left hover:bg-hover aria-[current]:bg-sel aria-[current]:shadow-[inset_3px_0_0_var(--mark)]"
            >
              <span className="block truncate text-[11px] text-fg-3">{matchName(match)}</span>
              <span className="mt-0.5 line-clamp-2 break-words text-xs leading-[17px] text-fg-2">
                <MatchText match={match} />
              </span>
            </button>
          </li>
        ))}
      </ol>
    </section>
  );
}
