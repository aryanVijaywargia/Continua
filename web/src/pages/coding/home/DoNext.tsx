import type { ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { CodingActivity } from '../../../api/coding';
import { Card, CardHead, LoadError, Planned, QUIET_ACTION, Waiting } from '../kit';
import { placesOf, problemsOf } from '../suggestions/kinds';
import { Updating } from '../suggestions/parts';
import { useSuggestions } from '../suggestions/useSuggestions';
import { modelName, PATHS } from '../words';

const SHOWN = 4;
/** The card is higher beside the chart of a wide window. */
const SHOWN_WIDE = 6;
const NEW_MODEL_MS = 14 * 24 * 3_600_000;

/** The first suggestions, which make the setup of the person better. */
export function DoNext({ newest }: { newest?: CodingActivity['new_models'][number] }) {
  const { claimsQuery, findingsQuery, open, outdated, unused } = useSuggestions();
  const failed = [findingsQuery, claimsQuery].find(({ data, isError }) => isError && !data);
  const isNew = newest && Date.parse(newest.first_seen_at) > Date.now() - NEW_MODEL_MS;

  if (failed?.error) {
    return (
      <LoadError
        title="Could not load the suggestions."
        error={failed.error}
        onRetry={() => void failed.refetch()}
      />
    );
  }
  if (findingsQuery.isPending || claimsQuery.isPending) return <Waiting className="h-[320px]" />;
  const problems = problemsOf(open);
  return (
    <Card labelledBy="do-next">
      <CardHead id="do-next" title="Do next" note={outdated ? <Updating /> : null}>
        {problems.length > SHOWN ? (
          <Link to={PATHS.suggestions} className={`-mr-2 ${QUIET_ACTION}`}>
            All {problems.length}
            <span className="sr-only"> suggestions</span>
          </Link>
        ) : null}
      </CardHead>
      <ul className="-mx-2 my-0 list-none divide-y divide-line p-0">
        {problems.slice(0, SHOWN_WIDE).map((problem, index) => (
          <li
            key={problem.kind}
            className={index < SHOWN ? undefined : 'hidden min-[2160px]:block'}
          >
            <Row
              to={`${PATHS.suggestions}#${problem.suggestions[0].id}`}
              label={`Open: ${problem.title}`}
              title={problem.title}
            >
              <span className="block text-xs text-fg-3">{placesOf(problem)}</span>
            </Row>
          </li>
        ))}
        {unused.length > 0 ? (
          <li>
            <Row to={PATHS.switchOff} title="Some skills or MCP servers are never used">
              <span className="block text-xs text-fg-3">You could switch them off</span>
            </Row>
          </li>
        ) : null}
        {open.length + unused.length === 0 ? (
          <li className="px-2 py-2 text-fg-2">
            Nothing to change right now. A suggestion shows up here when something comes back in
            several sessions.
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
