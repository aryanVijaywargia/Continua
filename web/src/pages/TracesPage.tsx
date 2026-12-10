import { keepPreviousData, useQuery } from '@tanstack/react-query';
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';
import { useLocation } from 'react-router-dom';
import { Download, ListFilter, SlidersHorizontal, X } from 'lucide-react';
import { fetchTraces, isAuthError } from '../api/client';
import { AuthErrorBanner } from '../components/AuthErrorBanner';
import { Kbd } from '../components/DebuggerKit';
import { PaginationControls } from '../components/PaginationControls';
import { TabPanel, Tabs } from '../components/ui/Tabs';
import { useTracesSearchParams } from '../hooks/useTracesSearchParams';
import { downloadJsonFile } from '../utils/downloadJson';
import { DEFAULT_PAGE_SIZE, getLastValidOffset } from '../utils/pagination';
import {
  buildCanonicalQueryString,
  deriveActiveChips,
  isoToLocalDateInputValue,
  localDateToISOEnd,
  localDateToISOStart,
  timeRangeMs,
  toTracesFetchParams,
  TRACE_TIME_RANGES,
  type TracesFilterState,
} from '../utils/tracesSearchParams';
import { isTypingTarget } from './traces/keyboard';
import { TracesAdvancedPanel } from './traces/TracesAdvancedPanel';
import { TracesColumnsMenu } from './traces/TracesColumnsMenu';
import { TracesKpiStrip } from './traces/TracesKpiStrip';
import { TracesTable } from './traces/TracesTable';
import { useHiddenTraceColumns } from './traces/traceColumns';
import { countAdvancedFilters, formatCount } from './traces/traceListFormat';
import { summarizeTraces, TRACE_SAMPLE_LIMIT } from './traces/traceStats';
import {
  activeTraceView,
  clearViewFilters,
  TRACE_VIEWS,
  viewFilters,
  type TraceViewId,
} from './traces/traceViews';

const DEBOUNCE_MS = 300;
const LIVE_REFRESH_MS = 5000;
const SUMMARY_REFRESH_MS = 30_000;
const ADVANCED_PANEL_ID = 'traces-advanced-filters';
const VIEW_TABS_ID = 'traces-view';
const SEARCH_HINT_ID = 'traces-search-hint';
const HEADER_CONTROL_CLASS =
  'inline-flex h-[30px] items-center gap-[7px] rounded-[3px] border border-line-strong bg-ground px-2.5 text-[13px] text-fg hover:bg-hover';
const DATE_INPUT_CLASS =
  'h-[30px] w-[132px] min-w-0 rounded-[3px] border border-line-strong bg-ground px-2 text-xs text-fg';

type SetFilters = ReturnType<typeof useTracesSearchParams>['setFilters'];
type DraftKey = 'q' | 'user_id' | 'engine_instance_key' | 'min_duration_ms';

function normalizeDuration(value: string): string {
  const parsed = Number(value.trim());
  return Number.isInteger(parsed) && parsed > 0 ? String(parsed) : '';
}

const DRAFT_FIELDS: Record<
  DraftKey,
  {
    normalize: (value: string) => string;
    toFilters: (value: string) => Partial<TracesFilterState>;
  }
> = {
  q: { normalize: (value) => value.trim(), toFilters: (q) => ({ q: q || undefined }) },
  user_id: {
    normalize: (value) => value.trim(),
    toFilters: (userId) => ({ user_id: userId || undefined }),
  },
  engine_instance_key: {
    normalize: (value) => value.trim(),
    toFilters: (key) => ({ engine_instance_key: key || undefined }),
  },
  min_duration_ms: {
    normalize: normalizeDuration,
    toFilters: (ms) => ({ min_duration_ms: ms ? Number(ms) : undefined }),
  },
};

/**
 * A typed filter that commits after a pause or on Enter. The first commit
 * pushes a history entry and later ones replace it, so Back returns to the
 * list as it was before the edit.
 */
function useDraftFilter(key: DraftKey, filters: TracesFilterState, setFilters: SetFilters) {
  const { normalize, toFilters } = DRAFT_FIELDS[key];
  const committed = filters[key]?.toString() ?? '';
  const [draft, setDraft] = useState(committed);

  useEffect(() => setDraft(committed), [committed]);

  const commit = useCallback(
    (value: string) => {
      const next = normalize(value);
      setDraft(next);
      if (next !== committed) {
        setFilters(toFilters(next), committed ? 'replace' : 'push');
      }
    },
    [committed, normalize, setFilters, toFilters]
  );

  useEffect(() => {
    if (normalize(draft) === committed) {
      return;
    }
    const timeoutId = window.setTimeout(() => commit(draft), DEBOUNCE_MS);
    return () => window.clearTimeout(timeoutId);
  }, [commit, committed, draft, normalize]);

  return {
    value: draft,
    onChange: setDraft,
    onKeyDown: (event: ReactKeyboardEvent<HTMLInputElement>) => {
      if (event.key === 'Enter') {
        commit(event.currentTarget.value);
      }
    },
    commit,
  };
}

/** One page of traces for `filters`, refetched while Live is on. */
function useTracePage(
  name: string,
  filters: TracesFilterState,
  options: { enabled: boolean; refetchInterval: number | false }
) {
  return useQuery({
    queryKey: [name, buildCanonicalQueryString(filters), filters.range ?? null],
    queryFn: () => fetchTraces(toTracesFetchParams(filters, Date.now())),
    placeholderData: keepPreviousData,
    ...options,
  });
}

function getDateRangeError(startDate: string, endDate: string): string | null {
  return startDate && endDate && startDate > endDate
    ? 'Start date must be on or before the end date.'
    : null;
}

function getErrorMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Unknown error';
}

export function TracesPage() {
  const location = useLocation();
  const { filters, setFilters, clearAll, clearChip } = useTracesSearchParams();
  const search = useDraftFilter('q', filters, setFilters);
  const userId = useDraftFilter('user_id', filters, setFilters);
  const engineInstanceKey = useDraftFilter('engine_instance_key', filters, setFilters);
  const minDuration = useDraftFilter('min_duration_ms', filters, setFilters);
  const searchRef = useRef<HTMLInputElement>(null);
  const [live, setLive] = useState(true);
  const [hiddenColumns, setColumnHidden] = useHiddenTraceColumns();

  useEffect(() => {
    const focusSearch = (event: KeyboardEvent) => {
      if (
        event.key !== '/' ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey ||
        isTypingTarget(event.target)
      ) {
        return;
      }
      event.preventDefault();
      searchRef.current?.focus();
    };
    window.addEventListener('keydown', focusSearch);
    return () => window.removeEventListener('keydown', focusSearch);
  }, []);

  const rangeMs = timeRangeMs(filters.range);
  const startDate = isoToLocalDateInputValue(filters.start_time_from);
  const endDate = isoToLocalDateInputValue(filters.start_time_to);
  const dateRangeError = getDateRangeError(startDate, endDate);
  const tableOptions = {
    enabled: !dateRangeError,
    refetchInterval: live ? LIVE_REFRESH_MS : (false as const),
  };
  // The view counts and the KPI sample (up to 200 traces) refresh less often than the table.
  const summaryOptions = {
    enabled: !dateRangeError,
    refetchInterval: live ? SUMMARY_REFRESH_MS : (false as const),
  };
  // Counts and KPIs describe the filters without the view preset.
  const scope: TracesFilterState = {
    ...clearViewFilters(filters),
    offset: 0,
    sort_by: undefined,
    sort_dir: undefined,
  };
  const tracesQuery = useTracePage('traces', filters, tableOptions);
  const summaryQuery = useTracePage(
    'traces-summary',
    { ...scope, limit: TRACE_SAMPLE_LIMIT },
    summaryOptions
  );
  const failedQuery = useTracePage(
    'traces-count',
    { ...scope, ...viewFilters('failed'), limit: 1 },
    summaryOptions
  );
  const runningQuery = useTracePage(
    'traces-count',
    { ...scope, ...viewFilters('running'), limit: 1 },
    summaryOptions
  );
  const activeView = activeTraceView(filters);
  // A disabled query still shows its placeholder; an invalid range shows no numbers.
  const summary = dateRangeError ? undefined : summaryQuery.data;
  const viewCounts: Partial<Record<TraceViewId, number>> = dateRangeError
    ? {}
    : {
        all: summaryQuery.data?.total,
        failed: failedQuery.data?.total,
        running: runningQuery.data?.total,
      };
  // The table refreshes more often, so its total is the newer count for the selected view.
  const tableTotal = tracesQuery.isPlaceholderData ? undefined : tracesQuery.data?.total;
  if (activeView && activeView in viewCounts && tableTotal !== undefined) {
    viewCounts[activeView] = tableTotal;
  }
  const sampleStats = summary ? summarizeTraces(summary.traces) : null;

  const traces = tracesQuery.data?.traces ?? [];
  const total = tracesQuery.data?.total ?? 0;
  const currentListUrl = `${location.pathname}${location.search}`;
  const activeChips = deriveActiveChips(filters);
  const hasActiveFilters = activeChips.length > 0;
  // The selected view tab already shows its status and duration filters.
  const filtersBeyondView = activeView ? clearViewFilters(filters) : filters;
  const barChips = deriveActiveChips(filtersBeyondView).filter((chip) => chip.key !== 'q');
  const advancedFilterCount = countAdvancedFilters(filtersBeyondView);
  const [advancedOpen, setAdvancedOpen] = useState(advancedFilterCount > 0);

  useEffect(() => {
    if (advancedFilterCount > 0) {
      setAdvancedOpen(true);
    }
  }, [advancedFilterCount]);

  useEffect(() => {
    if (traces.length !== 0 || total === 0 || filters.offset === 0) {
      return;
    }
    const lastValidOffset = getLastValidOffset(total, filters.limit ?? DEFAULT_PAGE_SIZE);
    if (lastValidOffset !== filters.offset) {
      setFilters({ offset: lastValidOffset }, 'replace');
    }
  }, [filters.limit, filters.offset, setFilters, total, traces.length]);

  const handleExport = () => {
    downloadJsonFile('continua-traces.json', {
      exported_at: new Date().toISOString(),
      source: currentListUrl,
      filters,
      total,
      count: traces.length,
      traces,
    });
  };

  const handleStartedSortToggle = () => {
    setFilters(
      {
        sort_by: 'started_at',
        sort_dir:
          filters.sort_by === 'started_at' && filters.sort_dir === 'asc' ? 'desc' : 'asc',
      },
      'push'
    );
  };

  const timeValue =
    filters.range ?? (filters.start_time_from || filters.start_time_to ? 'custom' : 'all');
  const handleTimeChange = (value: string) => {
    if (value === 'custom') {
      // Start the custom range on the day the rolling range started, or today.
      const startDay = isoToLocalDateInputValue(
        new Date(Date.now() - (rangeMs ?? 0)).toISOString()
      );
      setFilters({ range: undefined, start_time_from: localDateToISOStart(startDay) }, 'push');
      return;
    }
    setFilters(
      {
        range: TRACE_TIME_RANGES.find((option) => option.value === value)?.value,
        start_time_from: undefined,
        start_time_to: undefined,
      },
      'push'
    );
  };

  const engineDefinitionItems = Array.from(
    new Set(
      [
        ...traces.map((trace) => trace.engine?.definition_name),
        filters.engine_definition_name,
      ].filter((name): name is string => Boolean(name))
    )
  ).sort();

  const now = summaryQuery.dataUpdatedAt || Date.now();
  const viewTabs = TRACE_VIEWS.map((view) => {
    const count = viewCounts[view.id];
    return {
      id: view.id,
      label: (
        <>
          {view.label}
          {count === undefined ? null : (
            <>
              {' '}
              <span
                className={`font-mono text-[11px] ${
                  view.id === 'failed' && count > 0 ? 'text-err' : 'text-fg-3'
                }`}
              >
                {formatCount(count)}
              </span>
            </>
          )}
        </>
      ),
    };
  });

  const results = dateRangeError ? (
    <div className="app-empty-state">Fix the date range to load traces.</div>
  ) : tracesQuery.isPending && !tracesQuery.data ? (
    <div className="app-empty-state">Loading traces...</div>
  ) : tracesQuery.error && !tracesQuery.data ? (
    <div className="app-empty-state">Retry the request or adjust your filters to continue.</div>
  ) : traces.length === 0 ? (
    <div className="app-empty-state">
      <h2 className="text-base font-semibold text-fg">
        {hasActiveFilters ? 'No matching traces' : 'No traces yet'}
      </h2>
      <p className="mt-2">
        {hasActiveFilters
          ? 'Try broadening the filters or clearing them entirely.'
          : 'Start sending traces from your application to see them here.'}
      </p>
    </div>
  ) : (
    <>
      <TracesTable
        hiddenColumns={hiddenColumns}
        onSortStarted={handleStartedSortToggle}
        p95DurationMs={sampleStats?.p95DurationMs ?? null}
        projectId={filters.project_id}
        returnTo={currentListUrl}
        sortable={!filters.q}
        sortDir={filters.sort_dir}
        sortedByStarted={filters.sort_by === 'started_at'}
        traces={traces}
      />
      <footer className="flex flex-wrap items-center gap-x-6 gap-y-2 px-5 py-2.5">
        <p className="m-0 hidden text-xs text-fg-3 lg:block">
          Move with <Kbd>J</Kbd> <Kbd>K</Kbd>, open with <Kbd>Enter</Kbd>
        </p>
        <div className="min-w-0 flex-1">
          <PaginationControls
            offset={filters.offset}
            pageSize={filters.limit ?? DEFAULT_PAGE_SIZE}
            total={total}
            currentItemCount={traces.length}
            onOffsetChange={(offset) => setFilters({ offset }, 'push')}
            onPageSizeChange={(limit) => setFilters({ limit }, 'push')}
            onRepairOffset={(offset) => setFilters({ offset }, 'replace')}
          />
        </div>
      </footer>
    </>
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex flex-wrap items-center gap-2 px-5 pb-2.5 pt-3.5">
        <h1 className="m-0 flex-1 font-condensed text-[22px] font-semibold leading-tight tracking-[-0.01em] text-fg">
          Traces
        </h1>
        <button
          type="button"
          aria-pressed={live}
          onClick={() => setLive((isLive) => !isLive)}
          title={live ? 'Refreshes every 5 seconds. Select to pause.' : 'Paused. Select to resume.'}
          className={HEADER_CONTROL_CLASS}
        >
          <span
            aria-hidden="true"
            className={`h-[7px] w-[7px] rounded-full ${live ? 'bg-accent' : 'border border-fg-3'}`}
          />
          Live
        </button>
        <select
          aria-label="Time range"
          value={timeValue}
          onChange={(event) => handleTimeChange(event.target.value)}
          className={HEADER_CONTROL_CLASS}
        >
          <option value="all">All time</option>
          {TRACE_TIME_RANGES.map((option) => (
            <option key={option.value} value={option.value}>
              {option.label}
            </option>
          ))}
          <option value="custom">Custom dates</option>
        </select>
        {timeValue === 'custom' ? (
          <span className="inline-flex items-center gap-1.5">
            <input
              aria-label="Start Date"
              type="date"
              value={startDate}
              onChange={(event) =>
                setFilters(
                  {
                    start_time_from: event.target.value
                      ? localDateToISOStart(event.target.value)
                      : undefined,
                  },
                  'push'
                )
              }
              className={DATE_INPUT_CLASS}
            />
            <span aria-hidden="true" className="text-fg-3">
              –
            </span>
            <input
              aria-label="End Date"
              type="date"
              value={endDate}
              onChange={(event) =>
                setFilters(
                  {
                    start_time_to: event.target.value
                      ? localDateToISOEnd(event.target.value)
                      : undefined,
                  },
                  'push'
                )
              }
              className={DATE_INPUT_CLASS}
            />
          </span>
        ) : null}
        <TracesColumnsMenu
          buttonClassName={HEADER_CONTROL_CLASS}
          hidden={hiddenColumns}
          onToggle={setColumnHidden}
        />
        <button type="button" onClick={handleExport} className={HEADER_CONTROL_CLASS}>
          <Download aria-hidden="true" className="h-3.5 w-3.5" />
          Export
        </button>
      </header>

      <Tabs<TraceViewId | ''>
        className="border-b border-line px-3.5"
        idPrefix={VIEW_TABS_ID}
        label="Views"
        onChange={(id) => {
          if (id) {
            setFilters(viewFilters(id), 'push');
          }
        }}
        tabs={viewTabs}
        value={activeView ?? ''}
      />

      <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-2.5">
        <div className="flex min-w-0 flex-[1_1_320px] flex-wrap items-center gap-1.5 rounded-[3px] border border-line-strong bg-panel px-2 py-1">
          <ListFilter aria-hidden="true" className="h-4 w-4 shrink-0 text-fg-3" />
          {barChips.map((chip) => (
            <span
              key={chip.key}
              className="inline-flex min-w-0 max-w-[280px] items-center gap-1.5 rounded-[4px] bg-hover py-0.5 pl-[7px] pr-1 font-mono text-xs text-fg"
            >
              <span className="shrink-0 text-fg-3">{chip.label}</span>
              <span className="truncate" title={chip.value}>
                {chip.value}
              </span>
              <button
                type="button"
                aria-label={`Clear ${chip.label} filter`}
                onClick={() => clearChip(chip.key)}
                className="inline-flex shrink-0 text-fg-3 hover:text-fg"
              >
                <X aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            </span>
          ))}
          <input
            ref={searchRef}
            aria-label="Search"
            aria-describedby={SEARCH_HINT_ID}
            value={search.value}
            onChange={(event) => search.onChange(event.target.value)}
            onKeyDown={search.onKeyDown}
            placeholder="Search names, IDs, users, sessions, steps"
            className="min-w-0 flex-[1_1_200px] border-0 bg-transparent px-0 py-1 font-mono text-xs text-fg placeholder:text-fg-3"
          />
          <span id={SEARCH_HINT_ID} className="sr-only">
            Search checks trace names and IDs, user IDs, session IDs, and step names. Press / to
            focus it.
          </span>
          {search.value ? (
            <button
              type="button"
              aria-label="Clear search"
              onClick={() => search.commit('')}
              className="inline-flex shrink-0 text-fg-3 hover:text-fg"
            >
              <X aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          ) : null}
          <kbd
            aria-hidden="true"
            className="rounded-[4px] border border-line-strong px-[5px] font-mono text-[11px] text-fg-3"
          >
            /
          </kbd>
        </div>
        <button
          type="button"
          aria-expanded={advancedOpen}
          aria-controls={ADVANCED_PANEL_ID}
          onClick={() => setAdvancedOpen((open) => !open)}
          className={`${HEADER_CONTROL_CLASS} ${
            advancedOpen || advancedFilterCount > 0 ? 'border-accent bg-accent-bg text-accent' : ''
          }`}
        >
          <SlidersHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
          Advanced
          {advancedFilterCount > 0 ? (
            <span className="font-mono text-[11px]">{advancedFilterCount} active</span>
          ) : null}
        </button>
        {hasActiveFilters ? (
          <button
            type="button"
            className="text-xs font-medium text-fg-3 hover:text-fg"
            onClick={clearAll}
          >
            Clear ({activeChips.length})
          </button>
        ) : null}
        <span className="text-xs text-fg-3">
          {tracesQuery.isPlaceholderData && !dateRangeError
            ? 'Refreshing…'
            : 'Filters are saved in the page URL'}
        </span>
      </div>

      {advancedOpen ? (
        <TracesAdvancedPanel
          engineDefinitions={engineDefinitionItems}
          engineInstanceKey={engineInstanceKey}
          filters={filters}
          id={ADVANCED_PANEL_ID}
          minDuration={minDuration}
          setFilters={setFilters}
          userId={userId}
        />
      ) : null}

      <TracesKpiStrip
        failed={viewCounts.failed}
        fromMs={
          rangeMs
            ? now - rangeMs
            : filters.start_time_from
              ? Date.parse(filters.start_time_from)
              : undefined
        }
        now={now}
        sample={summary?.traces}
        searchActive={Boolean(filters.q)}
        stats={sampleStats}
        toMs={filters.start_time_to ? Date.parse(filters.start_time_to) : undefined}
        total={viewCounts.all}
      />

      {tracesQuery.error ? (
        isAuthError(tracesQuery.error) ? (
          <AuthErrorBanner message={getErrorMessage(tracesQuery.error)} />
        ) : (
          <div className="border-b border-err-line bg-err-bg px-5 py-3 text-sm text-err">
            <span>Could not load traces</span>: {getErrorMessage(tracesQuery.error)}
            <button
              type="button"
              className="ml-3 font-semibold underline underline-offset-2"
              onClick={() => void tracesQuery.refetch()}
            >
              Retry
            </button>
          </div>
        )
      ) : null}
      {dateRangeError ? (
        <div className="border-b border-err-line bg-err-bg px-5 py-3 text-sm text-err">
          {dateRangeError}
        </div>
      ) : null}

      {activeView ? (
        <TabPanel id={activeView} idPrefix={VIEW_TABS_ID}>
          {results}
        </TabPanel>
      ) : (
        results
      )}
    </div>
  );
}
