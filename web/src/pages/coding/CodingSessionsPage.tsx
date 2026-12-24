import { useEffect, useRef } from 'react';
import { X } from 'lucide-react';
import { useOutletContext, useSearchParams } from 'react-router-dom';
import type { CodingFactKind, CodingSessionSort, CodingStatus } from '../../api/coding';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../hooks/useMediaQuery';
import { focusPage } from './focusPage';
import {
  Action,
  Card,
  LoadError,
  PAGE,
  PageTitle,
  PICKED_CARD,
  SECOND_ACTION,
  STACK,
  Waiting,
} from './kit';
import { FilterSelect } from './parts';
import { useCodingSessions } from './queries';
import { SearchBox } from './SearchBox';
import { Purpose } from './simple';
import { DayStrip } from './sessions/DayStrip';
import { SessionList } from './sessions/SessionList';
import { SessionPeek } from './sessions/SessionPeek';
import { EXTENSION_NAMES, readSessionsSearch, SORT_NAMES, timeText } from './sessionsSearch';
import { useCodingView } from './view';
import { FACT_FILTERS, modelName, plural, serverName } from './words';

/** From here, a session fits beside the list. */
const TWO_COLUMNS = '(min-width: 1800px)';

/** All sessions, with a search in everything that was said and done in them. */
export function CodingSessionsPage() {
  useDocumentTitle('Sessions of coding agents');
  const status = useOutletContext<CodingStatus>();
  const { period, query: scope } = useCodingView();
  const [search, setSearch] = useSearchParams();
  const own = readSessionsSearch(search);
  const time = timeText(own);
  // A time in the address is in place of the chosen period, not only the part in both.
  const { from, to } = time ? own : scope;
  const query = { ...scope, ...own, from, to };
  // A search waits for the end of the import, because it reads all stored text each time.
  const sessionsRead = own.q && status.state === 'importing' ? undefined : status.import?.sessions;
  const sessionsQuery = useCodingSessions(query, sessionsRead);
  const pages = sessionsQuery.data?.pages ?? [];
  const sessions = pages.flatMap((page) => page.sessions);
  const { facets, total } = pages.at(-1) ?? {};
  // Until the answer comes, the number is that of the filter before.
  const known = sessionsQuery.isPlaceholderData ? undefined : total;
  const facts = facets?.facts ?? [];
  // The chosen one stays in the list, also when no session has it now.
  const shownFacts =
    own.fact && !facts.some(({ value }) => value === own.fact)
      ? [...facts, { value: own.fact, count: 0 }]
      : facts;
  const filtered = Boolean(own.fact || own.problem || own.q || own.model || own.extension || time);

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

  const isAllShown = !own.fact && !own.problem;
  const isWide = useMediaQuery(TWO_COLUMNS);
  const shown = search.get('show');
  // A session that comes in later does not take the place of the one that the person reads.
  const filters = JSON.stringify(query);
  const first = useRef<{ filters: string; id?: string }>({ filters });
  const kept = first.current.filters === filters ? first.current.id : undefined;
  const byId = (wanted?: string | null) => sessions.find(({ id }) => id === wanted);
  const picked = isWide ? (byId(shown) ?? byId(kept) ?? sessions[0]) : undefined;
  if (!sessionsQuery.isPlaceholderData) first.current = { filters, id: picked?.id };

  const shownPeriod = useRef(period);
  useEffect(() => {
    if (shownPeriod.current === period) return;
    shownPeriod.current = period;
    change({ from: undefined, to: undefined });
  });

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Sessions</PageTitle>
      <Purpose
        of="sessions"
        more="A session is one chat with a coding agent. Open one to see what the agent did and what went wrong, or search in all of the time that you choose at the top."
      >
        What did your agents do?
      </Purpose>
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
          label="Order"
          all={SORT_NAMES.last_activity}
          value={own.sort}
          onChange={(sort) => change({ sort })}
          options={(Object.entries(SORT_NAMES) as Array<[CodingSessionSort, string]>)
            .filter(([value]) => value !== 'last_activity')
            .map(([value, label]) => ({ value, label }))}
        />
      </div>
      <DayStrip from={own.from} to={own.to} onPick={(from, to) => change({ from, to })} />
      <div role="group" aria-label="Show" className="flex flex-wrap items-center gap-1.5">
        <Pill
          count={isAllShown ? known : undefined}
          isOn={isAllShown}
          onClick={() => change({ problem: undefined, fact: undefined })}
        >
          All
        </Pill>
        <Pill
          count={facets?.problems}
          isOn={Boolean(own.problem)}
          onClick={() => change({ problem: own.problem ? undefined : '1', fact: undefined })}
        >
          With a problem
        </Pill>
        {shownFacts.map(({ count, value }) => (
          <Pill
            key={value}
            count={count}
            isOn={value === own.fact}
            onClick={() =>
              change({ fact: value === own.fact ? undefined : value, problem: undefined })
            }
          >
            {FACT_FILTERS[value as CodingFactKind]}
          </Pill>
        ))}
      </div>
      {time || own.model || own.extension ? (
        <div className="-mt-1 flex flex-wrap gap-2">
          {time ? (
            <FilterChip onRemove={() => change({ from: undefined, to: undefined })}>
              {time}
            </FilterChip>
          ) : null}
          {own.model ? (
            <FilterChip onRemove={() => change({ model: undefined })}>
              {modelName(own.model)}
            </FilterChip>
          ) : null}
          {own.extension && own.extension_kind ? (
            <FilterChip
              onRemove={() => change({ extension: undefined, extension_kind: undefined })}
            >
              {`${EXTENSION_NAMES[own.extension_kind]} ${
                own.extension_kind === 'skill' ? own.extension : serverName(own.extension)
              }`}
            </FilterChip>
          ) : null}
        </div>
      ) : null}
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
              onClick={() => {
                change({
                  problem: undefined,
                  fact: undefined,
                  q: undefined,
                  from: undefined,
                  to: undefined,
                  model: undefined,
                  extension: undefined,
                  extension_kind: undefined,
                });
                focusPage();
              }}
            >
              Clear the search
            </button>
          ) : null}
        </Card>
      ) : (
        <div className="grid items-start gap-3 min-[1800px]:grid-cols-[minmax(0,1fr)_minmax(480px,34%)]">
          <Card className="!pb-1.5 !pt-1">
            <div aria-busy={sessionsQuery.isPlaceholderData} className="aria-busy:opacity-50">
              <SessionList
                onPick={isWide ? (id) => change({ show: id }) : undefined}
                onSort={(sort) => change({ sort })}
                picked={picked?.id}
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
          {picked ? (
            <div className={`rounded-[10px] ${PICKED_CARD}`}>
              <SessionPeek key={picked.id} q={own.q} session={picked} />
            </div>
          ) : null}
        </div>
      )}
    </div>
  );
}

/** A filter that a chart led to. A click takes it out. */
function FilterChip({ children, onRemove }: { children: string; onRemove: () => void }) {
  return (
    <button
      type="button"
      aria-label={`Leave out the filter ${children}`}
      onClick={() => {
        onRemove();
        focusPage();
      }}
      className="inline-flex min-h-[28px] min-w-0 items-center gap-1.5 rounded-[6px] bg-sel px-2 text-xs font-medium text-fg hover:bg-bar max-md:min-h-[40px]"
    >
      <span className="truncate">{children}</span>
      <X aria-hidden="true" className="h-3 w-3 shrink-0 text-fg-3" />
    </button>
  );
}

/** One of the kinds of sessions, with how many there are. */
function Pill({
  children,
  count,
  isOn,
  onClick,
}: {
  children: string;
  count?: number;
  isOn: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      aria-pressed={isOn}
      onClick={onClick}
      className="inline-flex min-h-[28px] items-center gap-1.5 rounded-[14px] border border-line px-3 text-xs font-medium text-fg-2 hover:bg-hover hover:text-fg aria-pressed:border-line-strong aria-pressed:bg-sel aria-pressed:text-fg max-md:min-h-[40px]"
    >
      {children}
      {count === undefined ? null : <span className="tabular-nums text-fg-3">{count}</span>}
    </button>
  );
}
