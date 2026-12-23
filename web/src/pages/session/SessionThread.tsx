import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { useEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import { Link } from 'react-router-dom';
import {
  fetchSpans,
  fetchTrace,
  type JsonValue,
  type SessionNarrativeTrace,
  type Span,
} from '../../api/client';
import { DateTime } from '../../components/ui/DateTime';
import { SpanKindTag } from '../../components/ui/SpanKindTag';
import { StatusPill } from '../../components/ui/StatusPill';
import { UnavailableDuration } from '../../components/ui/UnavailableDuration';
import { StepName, TraceName } from '../../components/ui/TraceName';
import { findPrimaryFailedSpan } from '../../utils/failureAnalysis';
import {
  formatCost,
  formatDerivedDuration,
  formatTokens,
  getTraceTiming,
  shownTraceStatus,
} from '../../utils/format';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import { compactJson } from '../../utils/safeJson';
import { summarizeTimelineEvent } from '../../utils/timeline';
import { isTerminalTraceStatus } from '../sessionCompareUtils';
import { CompareRoleButton } from './SessionCompareBar';
import { isUsageUnverified } from './sessionDisplay';
import { buildTurnSteps, extractMessageText, type TurnStep } from './sessionTurns';
import type {
  CompareRole,
  HistoryMode,
  SessionDetailCompareState,
} from './useSessionDetailSearchParams';

const MAX_STEP_CHIPS = 16;
const MAX_EVENT_LINES = 3;
const JSON_PREVIEW_CHARS = 280;

export interface SessionTurn {
  /** 1-based position in the session, by start time. */
  turn: number;
  trace: SessionNarrativeTrace;
}

interface TurnActions {
  assignCompareRole: (role: CompareRole, traceId: string, mode?: HistoryMode) => void;
  compare: SessionDetailCompareState;
  projectId?: string;
  returnTo: string;
  setComparePair: (baselineTraceId: string, candidateTraceId: string, mode?: HistoryMode) => void;
}

/**
 * True once the element has come near the viewport, and from then on. Without
 * IntersectionObserver (tests, old browsers) it is true at once.
 */
function useNearViewport(ref: RefObject<Element>): boolean {
  const [near, setNear] = useState(() => typeof IntersectionObserver !== 'function');

  useEffect(() => {
    const element = ref.current;
    if (near || !element) {
      return;
    }
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          setNear(true);
        }
      },
      { rootMargin: '600px 0px' }
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, [near, ref]);

  return near;
}

/** The conversation: one card for each turn (trace), oldest first. */
export function SessionThread({
  allTurns,
  turns,
  ...actions
}: TurnActions & {
  /** Every loaded turn, so a filtered card can still name its parent turn. */
  allTurns: SessionTurn[];
  turns: SessionTurn[];
}) {
  const turnByExternalTraceId = new Map(allTurns.map((turn) => [turn.trace.trace_id, turn]));

  return (
    <div className="flex max-w-[820px] flex-col gap-[22px]">
      {turns.map((turn) => (
        <TurnCard
          key={turn.trace.id}
          parent={
            turn.trace.lineage.parent_trace_id
              ? turnByExternalTraceId.get(turn.trace.lineage.parent_trace_id)
              : undefined
          }
          turn={turn}
          {...actions}
        />
      ))}
    </div>
  );
}

function TurnCard({
  assignCompareRole,
  compare,
  parent,
  projectId,
  returnTo,
  setComparePair,
  turn: { trace, turn },
}: TurnActions & { parent?: SessionTurn; turn: SessionTurn }) {
  const cardRef = useRef<HTMLElement>(null);
  const nearViewport = useNearViewport(cardRef);
  const projectQueryKey = projectId ?? null;
  // The narrative poll moves latest_activity_at while a turn runs, which changes
  // the key and refetches it. A key never goes stale, so a window focus or a
  // remount (view tab, status filter) does not refetch every loaded turn.
  const detailQuery = useQuery({
    queryKey: ['session-turn', trace.id, projectQueryKey, trace.status, trace.latest_activity_at],
    queryFn: () => Promise.all([fetchTrace(trace.id, projectId), fetchSpans(trace.id, projectId)]),
    enabled: nearViewport,
    placeholderData: keepPreviousData,
    staleTime: Infinity,
  });

  const traceHref = appendProjectToPath(`/traces/${trace.id}`, projectId);
  const spanHref = (spanId: string) =>
    appendProjectToPath(`/traces/${trace.id}?span=${encodeURIComponent(spanId)}`, projectId);
  const failed = trace.status === 'FAILED';
  const running = trace.status === 'RUNNING';
  const usageVerified = !isUsageUnverified([
    trace.total_tokens_in,
    trace.total_tokens_out,
    trace.total_cost_usd,
  ]);
  const events = trace.semantic_events.filter((event) => Boolean(event.event_type));
  const isSelectable = isTerminalTraceStatus(trace.status);
  const isSelected =
    compare.baseline_trace_id === trace.id || compare.candidate_trace_id === trace.id;
  const canCompareToParent = parent && isSelectable && isTerminalTraceStatus(parent.trace.status);
  const detail = detailQuery.data?.[0];
  // Only the detail has the status of an engine run.
  const withRun = { ...trace, run_status: detail?.run_status };
  const shownStatus = shownTraceStatus(withRun);
  const durationMs = trace.duration_ms ?? getTraceTiming(withRun).durationMs;
  const spans = detailQuery.data?.[1].spans;

  return (
    <article ref={cardRef} aria-label={`Turn ${turn}`} className="group flex flex-col gap-2.5">
      <header
        className={`flex flex-wrap items-center gap-x-3 gap-y-1 border-b pb-1.5 font-mono text-xs text-fg-2 ${
          failed ? 'border-err-line' : 'border-line'
        }`}
      >
        <span className="font-medium text-fg">Turn {turn}</span>
        <DateTime value={trace.started_at} />
        <Link
          to={traceHref}
          state={{ returnTo }}
          className="min-w-0 max-w-full truncate hover:text-fg hover:underline"
        >
          <TraceName name={trace.name} />
        </Link>
        <span className="flex-1" />
        {durationMs == null ? (
          <UnavailableDuration />
        ) : (
          <span>{formatDerivedDuration(durationMs)}</span>
        )}
        {usageVerified ? (
          <>
            <span>
              {formatTokens((trace.total_tokens_in ?? 0) + (trace.total_tokens_out ?? 0))} tok
            </span>
            <span>{formatCost(trace.total_cost_usd)}</span>
          </>
        ) : null}
        <StatusPill
          className="font-sans"
          label={trace.status === 'COMPLETED' ? 'OK' : undefined}
          status={shownStatus}
        />
      </header>

      {detailQuery.isError && !detailQuery.data ? (
        <TurnRow label="Details">
          <p className="text-xs text-err">
            Could not load this turn:{' '}
            {detailQuery.error instanceof Error ? detailQuery.error.message : 'Unknown error'}
          </p>
        </TurnRow>
      ) : detail && spans ? (
        <>
          <MessageRow label="User" value={detail.input} role="user" />
          <StepsRow spans={spans} spanHref={spanHref} returnTo={returnTo} traceHref={traceHref} />
        </>
      ) : (
        <TurnRow label="User">
          <p className="text-xs text-fg-3">Loading turn details…</p>
        </TurnRow>
      )}

      {events.length > 0 ? (
        <TurnRow label="Events">
          <ul className="flex flex-col gap-1 text-[13px] text-fg-2">
            {events.slice(0, MAX_EVENT_LINES).map((event) => (
              <li key={event.id} className="min-w-0 break-words">
                <span className="mr-2 font-mono text-[11px] text-fg-3">{event.event_type}</span>
                {summarizeTimelineEvent(event)}
              </li>
            ))}
            {events.length > MAX_EVENT_LINES ? (
              <li className="text-xs text-fg-3">
                +{events.length - MAX_EVENT_LINES} more in the trace
              </li>
            ) : null}
          </ul>
        </TurnRow>
      ) : null}

      {failed && spans ? (
        <ErrorRow spans={spans} spanHref={spanHref} returnTo={returnTo} traceHref={traceHref} />
      ) : null}

      {detail ? (
        running ? (
          <TurnRow label="Assistant">
            <p className="text-sm text-fg-3">
              {shownStatus === 'inactive' ? 'No agent is connected.' : 'Still running.'}
            </p>
          </TurnRow>
        ) : (
          <MessageRow label="Assistant" value={detail.output} role="assistant" />
        )
      ) : null}

      <div className="flex flex-wrap items-center gap-1.5 sm:pl-[88px]">
        {trace.lineage.type !== 'unlinked' ? (
          <span
            className="mr-1 text-[11px] text-fg-3"
            title={
              trace.lineage.type === 'explicit'
                ? 'The trace recorded its parent.'
                : 'Linked to an earlier trace by timing; nothing recorded the link.'
            }
          >
            {trace.lineage.type === 'explicit' ? 'Explicit link' : 'Inferred link'}
            {parent ? ` to turn ${parent.turn}` : ''}
          </span>
        ) : null}
        <span
          className={`flex flex-wrap items-center gap-1.5 ${
            isSelected
              ? ''
              : '[@media(hover:hover)]:opacity-0 focus-within:opacity-100 group-hover:opacity-100'
          }`}
        >
          <CompareRoleButton
            disabled={!isSelectable}
            isSelected={compare.baseline_trace_id === trace.id}
            label="Set baseline"
            onClick={() => assignCompareRole('baseline', trace.id)}
            title={!isSelectable ? 'Trace must complete before it can be compared' : undefined}
          />
          <CompareRoleButton
            disabled={!isSelectable}
            isSelected={compare.candidate_trace_id === trace.id}
            label="Set candidate"
            onClick={() => assignCompareRole('candidate', trace.id)}
            title={!isSelectable ? 'Trace must complete before it can be compared' : undefined}
          />
          {canCompareToParent ? (
            <CompareRoleButton
              disabled={false}
              isSelected={false}
              label="Compare to parent"
              onClick={() => setComparePair(parent.trace.id, trace.id)}
            />
          ) : null}
        </span>
      </div>
    </article>
  );
}

function TurnRow({ children, label, tone }: { children: ReactNode; label: string; tone?: 'err' }) {
  return (
    <div className="flex gap-3">
      <span
        className={`w-[76px] shrink-0 pt-[3px] font-mono text-[10px] uppercase tracking-[0.04em] ${
          tone === 'err' ? 'text-err' : 'text-fg-3'
        }`}
      >
        {label}
      </span>
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}

function MessageRow({
  label,
  role,
  value,
}: {
  label: string;
  role: 'user' | 'assistant';
  value: JsonValue | undefined;
}) {
  const text = extractMessageText(value, role);
  const tone = role === 'user' ? 'text-fg' : 'text-fg-2';

  if (text) {
    return (
      <TurnRow label={label}>
        <p className={`line-clamp-6 whitespace-pre-wrap break-words text-sm ${tone}`}>{text}</p>
      </TurnRow>
    );
  }
  if (value != null) {
    const json = compactJson(value);
    return (
      <TurnRow label={label}>
        <p className="break-all font-mono text-xs text-fg-2">
          {json.length > JSON_PREVIEW_CHARS ? `${json.slice(0, JSON_PREVIEW_CHARS)}…` : json}
        </p>
      </TurnRow>
    );
  }
  if (role === 'assistant') {
    return (
      <TurnRow label={label}>
        <p className="text-sm text-warn">No reply was recorded for this turn.</p>
      </TurnRow>
    );
  }
  return null;
}

function stepMeta(step: TurnStep): string {
  if (step.failedCount > 0) {
    return step.failedCount > 1 ? `failed ×${step.failedCount}` : 'failed';
  }
  const duration = formatDerivedDuration(step.durationMs);
  return step.count > 1 ? `×${step.count} · ${duration}` : duration;
}

function StepsRow({
  returnTo,
  spanHref,
  spans,
  traceHref,
}: {
  returnTo: string;
  spanHref: (spanId: string) => string;
  spans: Span[];
  traceHref: string;
}) {
  const steps = buildTurnSteps(spans);
  if (steps.length === 0) {
    return null;
  }

  return (
    <TurnRow label="Steps">
      <ul className="flex flex-wrap gap-1.5 font-mono">
        {steps.slice(0, MAX_STEP_CHIPS).map((step) => {
          const failed = step.failedCount > 0;
          return (
            <li key={step.spanId} className="min-w-0 max-w-full">
              <Link
                to={spanHref(step.spanId)}
                state={{ returnTo }}
                title={
                  step.count > 1 ? `${step.count} attempts, ${step.failedCount} failed` : undefined
                }
                className={`flex min-w-0 items-center gap-1.5 rounded-[3px] border px-2 py-[3px] text-xs ${
                  failed
                    ? 'border-err-line bg-err-bg text-err'
                    : 'border-line text-fg hover:bg-hover'
                }`}
              >
                <SpanKindTag kind={step.kind} className={failed ? '!text-err' : ''} />
                <span className="min-w-0 truncate">
                  <StepName name={step.name} />
                </span>
                <span className={`shrink-0 ${failed ? '' : 'text-fg-3'}`}>{stepMeta(step)}</span>
              </Link>
            </li>
          );
        })}
        {steps.length > MAX_STEP_CHIPS ? (
          <li>
            <Link
              to={traceHref}
              state={{ returnTo }}
              className="flex items-center rounded-[3px] px-2 py-[3px] text-xs text-fg-2 hover:bg-hover hover:text-fg"
            >
              +{steps.length - MAX_STEP_CHIPS} more
            </Link>
          </li>
        ) : null}
      </ul>
    </TurnRow>
  );
}

function ErrorRow({
  returnTo,
  spanHref,
  spans,
  traceHref,
}: {
  returnTo: string;
  spanHref: (spanId: string) => string;
  spans: Span[];
  traceHref: string;
}) {
  const failedSpan = findPrimaryFailedSpan(spans);
  const message =
    failedSpan?.error_message?.trim() ||
    spans.find((span) => span.status === 'FAILED' && span.error_message?.trim())?.error_message;

  return (
    <TurnRow label="Error" tone="err">
      <div className="flex flex-col gap-1.5 rounded-[3px] border border-err-line bg-err-bg px-3 py-2.5">
        <p className="max-h-40 overflow-auto whitespace-pre-wrap break-words font-mono text-xs text-fg">
          {message ?? 'The turn failed without an error message.'}
        </p>
        {failedSpan ? (
          <p className="text-xs text-fg-2">
            Failed step:{' '}
            <span className="font-mono">
              <StepName name={failedSpan.name} />
            </span>
          </p>
        ) : null}
        <Link
          to={failedSpan ? spanHref(failedSpan.span_id) : traceHref}
          state={{ returnTo }}
          className="self-start text-xs font-medium text-err hover:underline"
        >
          {failedSpan ? 'Open the failed step' : 'Open the trace'}
        </Link>
      </div>
    </TurnRow>
  );
}
