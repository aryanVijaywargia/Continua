import type { ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { CodingActivity, CodingSetupItem } from '../../../api/coding';
import { Card, CardHead, LoadError, Planned, QUIET_ACTION, Waiting } from '../kit';
import { placesOf, problemsOf } from '../suggestions/kinds';
import { Updating } from '../suggestions/parts';
import { extensionCounts, useSuggestions } from '../suggestions/useSuggestions';
import { useCodingCleanUp } from '../queries';
import { useAllTime } from '../view';
import { AGENT_NAMES, modelName, PATHS, plural } from '../words';

const SHOWN = 3;
const NEW_MODEL_MS = 14 * 24 * 3_600_000;

/** The first suggestions, which make the setup of the person better. */
export function DoNext({ newest }: { newest?: CodingActivity['new_models'][number] }) {
  const { claimsQuery, findingsQuery, open, outdated } = useSuggestions();
  // The same list as on Tools and MCP, so that both say the same number.
  const cleanUp = useCodingCleanUp(useAllTime());
  // What can be switched off is one line, and the others do not wait for it.
  const needed = [findingsQuery, claimsQuery, ...(open.length > 0 ? [] : [cleanUp])];
  const failed = needed.find(({ data, isError }) => isError && !data);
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
  if (needed.some(({ isPending }) => isPending)) {
    return <Waiting className="h-[216px]" />;
  }
  const problems = problemsOf(open);
  const items = cleanUp.data?.items ?? [];
  return (
    <Card labelledBy="do-next">
      <CardHead
        id="do-next"
        title="Do next"
        note={
          <>
            {problems.length > 0 ? 'What would help most, from Suggestions.' : null}{' '}
            {outdated ? <Updating /> : null}
          </>
        }
      >
        {problems.length > SHOWN ? (
          <Link to={PATHS.suggestions} className={`-mr-2 ${QUIET_ACTION}`}>
            All {problems.length}
            <span className="sr-only"> suggestions</span>
          </Link>
        ) : null}
      </CardHead>
      <ul className="-mx-2 my-0 list-none divide-y divide-line p-0">
        {problems.slice(0, SHOWN).map((problem) => (
          <li key={problem.kind}>
            <Row
              to={`${PATHS.suggestions}#${problem.suggestions[0].id}`}
              label={`Open: ${problem.title}`}
              title={problem.title}
            >
              <span className="block text-xs text-fg-3">{placesOf(problem)}</span>
            </Row>
          </li>
        ))}
        {items.length > 0 ? (
          <li>
            <CanGo items={items} />
          </li>
        ) : null}
        {open.length + items.length === 0 ? (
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

/** What can be switched off, in one line. What no session used is most of it. */
function CanGo({ items }: { items: readonly CodingSetupItem[] }) {
  const unused = items.filter(({ reason }) => reason === 'unused');
  const agentsOf = new Map<string, Set<string>>();
  for (const { agent, kind, name } of unused) {
    const key = `${kind} ${name}`;
    agentsOf.set(key, (agentsOf.get(key) ?? new Set()).add(AGENT_NAMES[agent]));
  }
  const agents = new Set([...agentsOf.values()].map((names) => [...names].sort().join(' or ')));
  const [same] = agents;
  const note =
    unused.length === 0
      ? 'Broken, out of date, or there two times'
      : agents.size === 1
        ? `No ${same} session used ${agentsOf.size === 1 ? 'it' : 'them'}`
        : 'For each of them, one of your agents loads it and never used it';
  const what = unused.length > 0 ? extensionCounts(unused) : plural(items.length, 'thing');
  return (
    <Row to={PATHS.switchOff} title={`You could switch off ${what}`}>
      <span className="block text-xs text-fg-3">{note}</span>
    </Row>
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
