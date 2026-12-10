import {
  focusManager,
  keepPreviousData,
  useQueries,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useEffect, useMemo, useState } from 'react';
import { useLocation, useSearchParams } from 'react-router-dom';
import { RefreshCw } from 'lucide-react';
import { fetchSpans, fetchTraces, isAuthError, type FetchTracesParams } from '../api/client';
import { AuthErrorBanner } from '../components/AuthErrorBanner';
import { formatCost, formatDuration, formatTokens } from '../utils/format';
import {
  appendProjectToPath,
  getProjectIdFromSearchParams,
} from '../utils/projectSearchParams';
import {
  CostByModel,
  DataCoverage,
  DurationByName,
  KpiCard,
  NeedsAttention,
  RangePicker,
  RunningNow,
  type AttentionState,
} from './overview/OverviewSections';
import {
  buildTracesLink,
  costByModel,
  describeCountChange,
  describeDurationChange,
  describeRateChange,
  describeSample,
  durationsByName,
  durationStats,
  formatShare,
  groupFailures,
  overviewWindow,
  parseOverviewRange,
  stepCoverage,
  summarizeUsage,
  type OverviewRange,
} from './overview/overviewData';

/** Traces loaded per period for the duration and cost figures (the list API maximum). */
const SAMPLE_LIMIT = 100;
/** Smallest page the list API serves; used where mostly the total matters. */
const COUNT_LIMIT = 20;
/** Most recent traces whose steps feed cost by model and data coverage. */
const STEP_SAMPLE_LIMIT = 20;
const RUNNING_ROW_LIMIT = 5;
const RUNNING_POLL_MS = 15_000;
const SPANS_STALE_MS = 30_000;
const DURATION_ROW_LIMIT = 8;
const ATTENTION_ROW_LIMIT = 6;

function plural(count: number, noun: string): string {
  return `${count.toLocaleString('en-US')} ${count === 1 ? noun : `${noun}s`}`;
}

function missingStepsNote(missing: number): string | null {
  return missing > 0 ? `Steps did not load for ${plural(missing, 'trace')}.` : null;
}

export function OverviewPage() {
  const location = useLocation();
  const queryClient = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();
  const returnTo = `${location.pathname}${location.search}`;
  const currentProjectId = getProjectIdFromSearchParams(searchParams);
  const projectKey = currentProjectId ?? null;
  const range = parseOverviewRange(searchParams.get('range'));
  // The range ends at this instant. Refresh, range changes, and returning to
  // the tab move it, which changes the query keys and loads fresh data. A
  // refetch under the old key would stretch the range past the prior period.
  const [anchor, setAnchor] = useState(() => Date.now());
  const { from, prior } = useMemo(() => overviewWindow(range, anchor), [range, anchor]);
  useEffect(
    () =>
      focusManager.subscribe((focused) => {
        if (focused) {
          setAnchor(Date.now());
        }
      }),
    []
  );

  const listQuery = (name: string, params: FetchTracesParams, enabled = true) => ({
    queryKey: ['overview', name, projectKey, anchor, params],
    queryFn: () => fetchTraces({ project_id: currentProjectId, ...params }),
    placeholderData: keepPreviousData,
    refetchOnWindowFocus: false,
    enabled,
  });
  const rangeQuery = useQuery(listQuery('range', { limit: SAMPLE_LIMIT, start_time_from: from }));
  const failedQuery = useQuery(
    listQuery('failed', { limit: COUNT_LIMIT, status: 'failed', start_time_from: from })
  );
  const attentionQuery = useQuery(
    listQuery('attention', { limit: COUNT_LIMIT, has_errors: true, start_time_from: from })
  );
  const runningQuery = useQuery({
    ...listQuery('running', { limit: COUNT_LIMIT, status: 'running', start_time_from: from }),
    refetchInterval: RUNNING_POLL_MS,
  });
  const priorQuery = useQuery(
    listQuery(
      'prior',
      { limit: SAMPLE_LIMIT, start_time_from: prior?.from, start_time_to: prior?.to },
      Boolean(prior)
    )
  );
  const priorFailedQuery = useQuery(
    listQuery(
      'prior-failed',
      { limit: COUNT_LIMIT, status: 'failed', start_time_from: prior?.from, start_time_to: prior?.to },
      Boolean(prior)
    )
  );

  const sample = rangeQuery.data?.traces ?? [];
  const stepSample = sample.slice(0, STEP_SAMPLE_LIMIT);
  const attentionTraces = attentionQuery.data?.traces ?? [];
  const runningTraces = (runningQuery.data?.traces ?? []).slice(0, RUNNING_ROW_LIMIT);
  const runningIds = new Set(runningTraces.map((trace) => trace.id));
  const spanTraceIds = [
    ...new Set([...stepSample, ...attentionTraces, ...runningTraces].map((trace) => trace.id)),
  ];
  // Only running traces poll, to keep their step counts current; Refresh
  // reloads the steps of the others.
  const spanQueries = useQueries({
    queries: spanTraceIds.map((id) => ({
      queryKey: ['spans', id, projectKey],
      queryFn: () => fetchSpans(id, currentProjectId),
      staleTime: SPANS_STALE_MS,
      refetchOnWindowFocus: false,
      refetchInterval: runningIds.has(id) ? RUNNING_POLL_MS : undefined,
    })),
  });
  const spansById = new Map(spanTraceIds.map((id, index) => [id, spanQueries[index]]));
  const spansOf = (traceId: string) => spansById.get(traceId)?.data?.spans;
  const settleSpans = (traceIds: string[]) => ({
    pending: traceIds.some((id) => spansById.get(id)?.isPending ?? true),
    missing: traceIds.filter((id) => spansById.get(id)?.isError).length,
  });

  const allQueries = [
    rangeQuery,
    failedQuery,
    attentionQuery,
    runningQuery,
    priorQuery,
    priorFailedQuery,
  ];
  const authError = allQueries.map((query) => query.error).find(isAuthError);
  if (authError) {
    return <AuthErrorBanner message={authError.message} />;
  }
  const loadError = allQueries.find((query) => query.error)?.error;

  const tracesLink = (extra?: Record<string, string>) =>
    appendProjectToPath(buildTracesLink(from, extra), currentProjectId);
  const total = rangeQuery.data?.total;
  // A failed count is only paired with a total from the same range; while a
  // range change is in flight, one of them may still be the previous range's.
  const failedTotal =
    rangeQuery.isPlaceholderData || failedQuery.isPlaceholderData ? undefined : failedQuery.data?.total;
  const priorTotal = priorQuery.data?.total;
  const priorFailedTotal =
    priorQuery.isPlaceholderData || priorFailedQuery.isPlaceholderData
      ? undefined
      : priorFailedQuery.data?.total;
  const runningTotal = runningQuery.data?.total;

  const durations = rangeQuery.data ? durationStats(sample) : null;
  const priorDurations = priorQuery.data ? durationStats(priorQuery.data.traces) : null;
  const usage = rangeQuery.data ? summarizeUsage(sample) : null;
  const priorSample = priorQuery.data?.traces.length ?? 0;
  const figuresNote = [
    total !== undefined && sample.length < total
      ? `Duration and cost use ${describeSample(sample.length, total)}. The trace and failure counts cover the whole range.`
      : null,
    prior && priorTotal !== undefined && priorSample < priorTotal
      ? `The p95 change uses ${describeSample(priorSample, priorTotal, `in ${prior.label}`)}.`
      : null,
  ]
    .filter(Boolean)
    .join(' ');
  // Stands in for the trace and step panels when there is nothing to derive from.
  const sampleMessage =
    rangeQuery.isError && !rangeQuery.data
      ? 'Could not load traces.'
      : rangeQuery.data?.traces.length === 0
        ? range === 'all'
          ? 'No traces yet.'
          : 'No traces in this range.'
        : undefined;

  const stepSpans = settleSpans(stepSample.map((trace) => trace.id));
  const loadedStepSpans =
    rangeQuery.data && !stepSpans.pending
      ? stepSample.flatMap((trace) => spansOf(trace.id) ?? [])
      : undefined;
  const stepNote =
    total !== undefined && stepSample.length > 0
      ? [`Steps of ${describeSample(stepSample.length, total)}.`, missingStepsNote(stepSpans.missing)]
          .filter(Boolean)
          .join(' ')
      : undefined;

  const attentionSpans = settleSpans(attentionTraces.map((trace) => trace.id));
  const failureGroups = groupFailures(
    attentionTraces.flatMap((trace) => {
      const spans = spansOf(trace.id);
      return spans ? [{ trace, spans }] : [];
    })
  );
  const hiddenGroups = failureGroups.length - ATTENTION_ROW_LIMIT;
  const attentionState: AttentionState = attentionQuery.isError
    ? { kind: 'error' }
    : !attentionQuery.data || attentionSpans.pending
      ? { kind: 'loading' }
      : attentionQuery.data.total === 0
        ? { kind: 'clear' }
        : {
            kind: 'groups',
            groups: failureGroups.slice(0, ATTENTION_ROW_LIMIT),
            notes: [
              attentionTraces.length < attentionQuery.data.total
                ? `Grouped from ${describeSample(attentionTraces.length, attentionQuery.data.total, 'with failures')}.`
                : null,
              hiddenGroups > 0
                ? `${plural(hiddenGroups, 'more failing step')} not shown; see All failures.`
                : null,
              missingStepsNote(attentionSpans.missing),
            ].filter((note): note is string => note !== null),
          };

  const durationRows = rangeQuery.data ? durationsByName(sample) : undefined;
  const durationNote =
    total !== undefined && sample.length > 0
      ? [
          `From ${describeSample(sample.length, total)}.`,
          durationRows && durationRows.length > DURATION_ROW_LIMIT
            ? `Showing the ${DURATION_ROW_LIMIT} slowest of ${durationRows.length} trace names.`
            : null,
        ]
          .filter(Boolean)
          .join(' ')
      : undefined;

  const setRange = (next: OverviewRange) => {
    const params = new URLSearchParams(searchParams);
    if (next === 'all') {
      params.delete('range');
    } else {
      params.set('range', next);
    }
    setAnchor(Date.now());
    setSearchParams(params, { replace: true });
  };

  const refresh = () => {
    setAnchor(Date.now());
    void queryClient.invalidateQueries({ queryKey: ['spans'] });
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      {loadError ? (
        <div className="border-b border-err-line bg-err-bg px-5 py-2.5 text-[13px] text-err">
          Overview data is partially unavailable. {loadError.message}
        </div>
      ) : null}

      <div className="flex flex-col gap-4 px-5 pb-6 pt-3.5">
        <header className="flex flex-wrap items-center gap-2">
          <h1 className="m-0 flex-1 font-condensed text-[22px] font-semibold tracking-[-0.01em] text-fg">
            Overview
          </h1>
          <RangePicker value={range} onChange={setRange} />
          <button
            type="button"
            onClick={refresh}
            className="inline-flex h-[30px] items-center gap-1.5 rounded-[3px] border border-line-strong px-2.5 text-[13px] text-fg hover:bg-hover"
          >
            <RefreshCw aria-hidden="true" className="h-3.5 w-3.5 text-fg-3" />
            Refresh
          </button>
        </header>

        <section
          aria-label="Key figures"
          className="grid grid-cols-[repeat(auto-fit,minmax(min(220px,100%),1fr))] gap-3"
        >
          <KpiCard
            footer={
              prior && total !== undefined && priorTotal !== undefined
                ? describeCountChange(total, priorTotal, prior.label)
                : undefined
            }
            label="Traces"
            to={tracesLink()}
            value={total?.toLocaleString('en-US') ?? '—'}
          />
          <KpiCard
            aside={failedTotal === undefined || !total ? undefined : plural(failedTotal, 'trace')}
            footer={
              prior &&
              total !== undefined &&
              failedTotal !== undefined &&
              priorTotal !== undefined &&
              priorFailedTotal !== undefined
                ? describeRateChange(
                    { failed: failedTotal, total },
                    { failed: priorFailedTotal, total: priorTotal },
                    prior.label
                  )
                : undefined
            }
            label="Failure rate"
            to={tracesLink({ status: 'failed' })}
            tone={total !== undefined && (failedTotal ?? 0) > 0 ? 'err' : 'default'}
            value={
              total === undefined || failedTotal === undefined ? '—' : formatShare(failedTotal, total)
            }
          />
          <KpiCard
            aside={durations ? `p50 ${formatDuration(durations.p50)}` : undefined}
            footer={
              prior && durations && priorDurations
                ? describeDurationChange(durations.p95, priorDurations.p95, prior.label)
                : undefined
            }
            label="p95 duration"
            to={
              durations
                ? tracesLink({ min_duration_ms: String(Math.max(Math.floor(durations.p95), 1)) })
                : tracesLink()
            }
            value={durations ? formatDuration(durations.p95) : '—'}
          />
          <KpiCard
            aside={usage && usage.tokens > 0 ? `${formatTokens(usage.tokens)} tokens` : undefined}
            footer={
              usage?.costPerTrace != null
                ? `${formatCost(usage.costPerTrace)} for each trace`
                : usage && sample.length > 0
                  ? 'No trace recorded a cost'
                  : undefined
            }
            label="Cost"
            to={tracesLink()}
            value={usage?.costUsd != null ? formatCost(usage.costUsd) : '—'}
          />
        </section>
        {figuresNote ? <p className="-mt-2 text-[11.5px] text-fg-3">{figuresNote}</p> : null}

        <div className="flex flex-wrap items-start gap-4">
          <div className="flex min-w-0 flex-[999_1_520px] flex-col gap-4">
            <NeedsAttention
              allLink={tracesLink({ has_errors: 'true' })}
              groupLink={(group) => tracesLink({ has_errors: 'true', q: group.step })}
              state={attentionState}
            />
            <DurationByName
              message={sampleMessage}
              note={durationNote}
              rows={durationRows?.slice(0, DURATION_ROW_LIMIT)}
            />
          </div>

          <div className="flex min-w-0 flex-[1_1_320px] flex-col gap-4">
            <RunningNow
              moreLink={
                runningTotal !== undefined && runningTotal > runningTraces.length
                  ? tracesLink({ status: 'running' })
                  : undefined
              }
              now={runningQuery.dataUpdatedAt || anchor}
              projectId={currentProjectId}
              returnTo={returnTo}
              rows={runningTraces.map((trace) => ({ trace, steps: spansOf(trace.id)?.length }))}
              state={runningQuery.isError ? 'error' : runningQuery.data ? 'ready' : 'loading'}
              total={runningTotal}
            />
            <CostByModel
              message={sampleMessage}
              models={loadedStepSpans ? costByModel(loadedStepSpans) : undefined}
              note={stepNote}
            />
            <DataCoverage
              coverage={loadedStepSpans ? stepCoverage(loadedStepSpans) : undefined}
              message={sampleMessage}
              note={stepNote}
            />
          </div>
        </div>
      </div>
    </div>
  );
}
