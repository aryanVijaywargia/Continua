import type { ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { CodingActivity } from '../../../api/coding';
import { Card, CardHead, LoadError, Planned, QUIET_ACTION, Waiting } from '../kit';
import { MarkDot } from '../simple';
import { Updating } from '../suggestions/parts';
import { useToDo } from '../suggestions/toDo';
import { modelName, PATHS, toDoPath } from '../words';

const SHOWN = 4;
const NEW_MODEL_MS = 14 * 24 * 3_600_000;

/** The first suggestions, which make the setup of the person better. */
export function DoNext({ newest }: { newest?: CodingActivity['new_models'][number] }) {
  const { cleanUp, entries, isPending, skillsQuery, suggestions } = useToDo();
  const { claimsQuery, findingsQuery, outdated } = suggestions;
  const failed = [findingsQuery, claimsQuery, cleanUp, skillsQuery].find(
    ({ data, isError }) => isError && !data
  );
  const isNew = newest && Date.parse(newest.first_seen_at) > Date.now() - NEW_MODEL_MS;

  // One part that fails does not hide what the others found.
  if (failed?.error && entries.length === 0) {
    return (
      <LoadError
        title="Could not load the suggestions."
        error={failed.error}
        onRetry={() => void failed.refetch()}
      />
    );
  }
  if (isPending) {
    return <Waiting className="h-[216px]" />;
  }
  return (
    <Card labelledBy="do-next">
      <CardHead
        id="do-next"
        title="Do next"
        note={
          <>
            {entries.length > 0 ? 'What would help most, from Suggestions.' : null}{' '}
            {outdated ? <Updating /> : null}
          </>
        }
      >
        {entries.length > SHOWN ? (
          <Link to={PATHS.suggestions} className={`-mr-2 ${QUIET_ACTION}`}>
            All {entries.length}
            <span className="sr-only"> suggestions</span>
          </Link>
        ) : null}
      </CardHead>
      <ul className="-mx-2 my-0 list-none divide-y divide-line p-0">
        {entries.slice(0, SHOWN).map(({ id, mark, note, title }) => (
          <li key={id}>
            <Row
              to={toDoPath(undefined, id)}
              label={`Open: ${title}`}
              title={
                <>
                  <span className="mr-2 inline-flex align-middle">
                    <MarkDot mark={mark} />
                  </span>
                  {title}
                </>
              }
            >
              <span className="block truncate pl-[15px] text-xs text-fg-3">{note}</span>
            </Row>
          </li>
        ))}
        {failed ? (
          <li className="flex flex-wrap items-center gap-x-3 px-2 py-2 text-fg-2">
            Could not load all of them.
            <button type="button" className={QUIET_ACTION} onClick={() => void failed.refetch()}>
              Try again
            </button>
          </li>
        ) : null}
        {entries.length === 0 ? (
          <li className="px-2 py-2 text-fg-2">
            {cleanUp.data?.reading
              ? 'Continua is still reading your sessions. What you can do shows up here after that.'
              : 'Nothing to change right now. A suggestion shows up here when something comes back in several sessions.'}
          </li>
        ) : null}
        {isNew ? (
          <li>
            <Row to={PATHS.evals} title={`${modelName(newest.model)} is new here`}>
              <span className="block text-xs text-fg-3">
                A skill that helped an older model may do nothing for this one. Testing your skills
                again: <Planned />
              </span>
            </Row>
          </li>
        ) : null}
      </ul>
    </Card>
  );
}

function Row({
  children,
  label,
  title,
  to,
}: {
  children: ReactNode;
  label?: string;
  title: ReactNode;
  to: string;
}) {
  return (
    <Link
      to={to}
      aria-label={label}
      className="flex items-center gap-2.5 rounded-[6px] px-2 py-2 hover:bg-hover"
    >
      <span className="min-w-0 flex-1">
        <span className="block font-medium [overflow-wrap:anywhere] [text-wrap:pretty]">
          {title}
        </span>
        {children}
      </span>
      <ChevronRight aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-fg-3" />
    </Link>
  );
}
