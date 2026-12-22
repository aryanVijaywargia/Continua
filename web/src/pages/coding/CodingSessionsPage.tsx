import { useOutletContext, useSearchParams } from 'react-router-dom';
import type { CodingFactKind, CodingSessionSort, CodingStatus } from '../../api/coding';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { Action, Card, LoadError, PAGE, PageTitle, SECOND_ACTION, STACK, Waiting } from './kit';
import { FilterSelect } from './parts';
import { useCodingSessions } from './queries';
import { SearchBox } from './SearchBox';
import { SessionsTable } from './SessionsTable';
import { readSessionsSearch, SORT_NAMES } from './sessionsSearch';
import { useCodingView } from './view';
import { FACT_FILTERS, plural } from './words';

const PROBLEM = 'problem';

/** All sessions, with a search in everything that was said and done in them. */
export function CodingSessionsPage() {
  useDocumentTitle('Sessions of coding agents');
  const status = useOutletContext<CodingStatus>();
  const { query: scope } = useCodingView();
  const [search, setSearch] = useSearchParams();
  const own = readSessionsSearch(search);
  const query = { ...scope, ...own };
  // A search waits for the end of the import, because it reads all stored text each time.
  const sessionsRead = own.q && status.state === 'importing' ? undefined : status.import?.sessions;
  const sessionsQuery = useCodingSessions(query, sessionsRead);
  const pages = sessionsQuery.data?.pages ?? [];
  const sessions = pages.flatMap((page) => page.sessions);
  const { facets, total } = pages.at(-1) ?? {};
  const facts = facets?.facts ?? [];
  // The chosen one stays in the list, also when no session has it now.
  const shownFacts =
    own.fact && !facts.some(({ value }) => value === own.fact)
      ? [...facts, { value: own.fact, count: 0 }]
      : facts;
  const filtered = Boolean(own.fact || own.problem || own.q);

  const change = (values: Record<string, string | undefined>) =>
    setSearch(
      (current) => {
        const next = new URLSearchParams(current);
        for (const [key, value] of Object.entries(values)) {
          if (value) next.set(key, value);
          else next.delete(key);
        }
        return next;
      },
      { replace: true }
    );

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Sessions</PageTitle>
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2">
        <div className="min-w-0 flex-[1_1_260px] max-md:basis-full">
          <SearchBox
            label="Search inside sessions"
            placeholder="A command, a file, or a word you typed"
            value={own.q ?? ''}
            onChange={(q) => change({ q: q || undefined })}
          />
        </div>
        <FilterSelect
          label="Show"
          all="All sessions"
          value={own.problem ? PROBLEM : own.fact}
          onChange={(value) =>
            change({
              problem: value === PROBLEM ? '1' : undefined,
              fact: value === PROBLEM ? undefined : value,
            })
          }
          options={[
            { value: PROBLEM, label: 'With a problem' },
            ...shownFacts.map(({ count, value }) => ({
              value,
              count,
              label: FACT_FILTERS[value as CodingFactKind],
            })),
          ]}
        />
        <FilterSelect
          label="Order"
          all={SORT_NAMES.last_activity}
          value={own.sort}
          onChange={(sort) => change({ sort })}
          options={(Object.entries(SORT_NAMES) as Array<[CodingSessionSort, string]>)
            .filter(([value]) => value !== 'last_activity')
            .map(([value, label]) => ({ value, label }))}
        />
      </div>
      <p role="status" className="m-0 -mt-1 text-xs tabular-nums text-fg-3">
        {total === undefined
          ? '\u00a0'
          : sessionsQuery.isPlaceholderData
            ? own.q
              ? 'Searching'
              : 'Loading'
            : `${plural(total, 'session')}${filtered ? ' found' : ''}`}
      </p>
      {sessionsQuery.isError && sessions.length === 0 ? (
        <LoadError
          title="Could not load the sessions."
          error={sessionsQuery.error}
          onRetry={() => void sessionsQuery.refetch()}
        />
      ) : sessionsQuery.isPending ? (
        <Waiting className="h-[620px]" />
      ) : sessions.length === 0 && !sessionsQuery.isPlaceholderData ? (
        <Card className="!py-6 text-fg-2">
          <p className="m-0">
            {filtered
              ? 'No session matches. Try another word, a longer period, or more projects.'
              : 'No sessions here. Choose a longer period at the top, or more projects.'}
          </p>
          {filtered ? (
            <button
              type="button"
              className={`mt-3 ${SECOND_ACTION}`}
              onClick={() => change({ problem: undefined, fact: undefined, q: undefined })}
            >
              Clear the search
            </button>
          ) : null}
        </Card>
      ) : (
        <Card className="!pb-1.5 !pt-1">
          <div aria-busy={sessionsQuery.isPlaceholderData} className="aria-busy:opacity-50">
            <SessionsTable
              keys
              label="Sessions"
              onSort={(sort) => change({ sort })}
              q={own.q}
              sessions={sessions}
              sort={own.sort}
            />
          </div>
          {sessionsQuery.hasNextPage ? (
            <div className="flex items-center gap-3 border-t border-line py-2">
              <Action
                busy={sessionsQuery.isFetchingNextPage}
                onClick={() => void sessionsQuery.fetchNextPage()}
              >
                Show more
              </Action>
              {sessionsQuery.isFetchNextPageError ? (
                <span role="alert" className="text-err">
                  {sessionsQuery.error.message}
                </span>
              ) : null}
            </div>
          ) : null}
        </Card>
      )}
    </div>
  );
}
