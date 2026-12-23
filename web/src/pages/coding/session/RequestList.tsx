import { Link } from 'react-router-dom';
import type { CodingRequest, CodingSession } from '../../../api/coding';
import { formatDuration } from '../../../utils/format';
import { TEXT_LINK } from '../kit';
import { FactLine } from '../parts';
import { plural, sessionPath } from '../words';
import { useKeptInView } from './useKeptInView';

/** The requests of a session. The copies from an earlier session stay folded until asked for. */
export function RequestList({
  continuedFrom,
  onSelect,
  onToggleInherited,
  requests,
  selectedId,
  showInherited,
}: {
  continuedFrom: CodingSession['continued_from'];
  onSelect: (number: number) => void;
  onToggleInherited: () => void;
  requests: readonly CodingRequest[];
  selectedId?: string;
  showInherited: boolean;
}) {
  const shown = requests.filter((request) => showInherited || !request.inherited);
  const selectedRef = useKeptInView<HTMLButtonElement>(selectedId);
  return (
    <nav aria-label="Requests">
      {continuedFrom?.inherited_steps === 0 ? (
        <p className="m-0 border-b border-line px-4 py-2.5 text-xs text-fg-2">
          Continued from{' '}
          <Link to={sessionPath(continuedFrom.session_id)} className={TEXT_LINK}>
            {continuedFrom.title ?? 'an earlier session'}
          </Link>
          .
        </p>
      ) : continuedFrom ? (
        <button
          type="button"
          aria-expanded={showInherited}
          onClick={onToggleInherited}
          className="block w-full border-b border-line px-4 py-2.5 text-left text-xs text-fg-2 hover:bg-hover"
        >
          Continued from{' '}
          <span className="text-fg">{continuedFrom.title ?? 'an earlier session'}</span>.{' '}
          <span className={TEXT_LINK}>
            {showInherited ? 'Hide' : 'Show'}{' '}
            {plural(continuedFrom.inherited_steps, 'earlier step')}
          </span>
        </button>
      ) : null}
      <ol className="m-0 list-none p-1.5">
        {shown.map((request) => (
          <li key={request.id}>
            <button
              ref={request.id === selectedId ? selectedRef : undefined}
              type="button"
              aria-current={request.id === selectedId ? 'true' : undefined}
              onClick={() => onSelect(request.number)}
              className="block w-full rounded-[6px] px-2.5 py-2 text-left hover:bg-hover aria-[current]:bg-sel"
            >
              <span className="flex items-baseline justify-between gap-2 text-xs tabular-nums text-fg-3">
                <span>
                  {request.number}
                  {request.inherited ? ', copied' : request.automatic ? ', not typed' : ''}
                </span>
                <span>
                  {formatDuration(request.length_ms)}, {plural(request.step_count, 'step')}
                </span>
              </span>
              <span className="mt-0.5 line-clamp-2 text-fg">
                {request.prompt ?? `Request ${request.number}`}
              </span>
              {request.facts[0] && !request.inherited ? (
                <span className="mt-1 block">
                  <FactLine fact={request.facts[0]} />
                </span>
              ) : null}
            </button>
          </li>
        ))}
      </ol>
    </nav>
  );
}
