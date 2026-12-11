import { useQuery, type UseQueryResult } from '@tanstack/react-query';
import { useEffect, useRef, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { X } from 'lucide-react';
import {
  fetchEngineRunHistory,
  fetchTrace,
  type EngineFailureSummary,
  type EngineHistoryEvent,
  type EnginePendingWorkResponse,
  type EngineRunHistoryResponse,
  type EngineTraceInfo,
  type EngineWaitState,
  type Trace,
} from '../../api/client';
import { formatProjectionStateLabel } from '../../components/engineProjectionState';
import { DateTime } from '../../components/ui/DateTime';
import { StatusPill } from '../../components/ui/StatusPill';
import { useMediaQuery } from '../../hooks/useMediaQuery';
import { isTerminalEngineStatus } from '../../utils/engineStateMachine';
import { formatDuration, formatRelativeTime, formatTimestamp } from '../../utils/format';
import { buildProjectPath } from '../../utils/projectSearchParams';
import { EngineRunControls } from '../EngineControlBar';
import { describeEngineWaitState, engineWaitTargetName, isQuarantineWait } from '../engineWaitState';
import { queryErrorMessage } from '../traceDetail/queryError';
import { stopsEnginePolling, useEnginePendingWork } from '../useEnginePendingWork';
import {
  ENGINE_RUNS_POLL_MS,
  describeEngineHistoryEvent,
  describePendingActivity,
  findWaitStart,
  plural,
  type EngineHistoryTone,
} from './engineRunsView';

const HISTORY_PAGE_LIMIT = 200;
/** Matches the `xl:` classes that put the panel beside the table. */
const SIDE_BY_SIDE_QUERY = '(min-width: 1280px)';
const ACTION_CLASS =
  'rounded-[3px] border px-3 py-[5px] text-[13px] hover:bg-hover disabled:cursor-not-allowed disabled:opacity-60';
const NOTE_CLASS = 'm-0 text-xs text-fg-2';
const TONE_CLASS: Record<EngineHistoryTone, string> = {
  default: 'text-fg',
  warn: 'text-warn',
  err: 'text-err',
};

/**
 * The selected run: identity, actions, the current wait, and the engine
 * history. The list row renders it at once; the trace detail adds the
 * start time and failure.
 */
export function EngineRunPanel({
  onClose,
  projectId,
  readOnly,
  returnTo,
  row,
  traceId,
}: {
  onClose: () => void;
  projectId?: string;
  readOnly: boolean;
  returnTo: string;
  row?: Trace;
  traceId: string;
}) {
  const panelRef = useRef<HTMLElement>(null);
  const sideBySide = useMediaQuery(SIDE_BY_SIDE_QUERY);
  const detailQuery = useQuery({
    queryKey: ['trace', traceId, projectId ?? null],
    queryFn: () => fetchTrace(traceId, projectId),
    refetchInterval: (query) => {
      const status = (row ?? query.state.data)?.engine?.status;
      return !readOnly && status && !isTerminalEngineStatus(status) ? ENGINE_RUNS_POLL_MS : false;
    },
  });
  const trace = row ?? detailQuery.data;

  useEffect(() => {
    if (!sideBySide) {
      panelRef.current?.scrollIntoView({ block: 'start' });
    }
  }, [sideBySide, traceId]);

  return (
    <aside
      ref={panelRef}
      aria-label="Selected run"
      className="min-w-0 scroll-mt-11 border-t border-line bg-panel xl:w-[380px] xl:shrink-0 xl:border-l xl:border-t-0"
    >
      <div className="xl:sticky xl:top-0 xl:max-h-screen xl:overflow-y-auto">
        {trace?.engine ? (
          <RunDetails
            key={traceId}
            engine={trace.engine}
            failure={detailQuery.data?.engine?.failure}
            projectId={projectId}
            readOnly={readOnly}
            returnTo={returnTo}
            startedAt={detailQuery.data?.engine?.created_at ?? trace.started_at}
            traceId={trace.id}
            onClose={onClose}
          />
        ) : (
          <div className="flex items-start gap-2 px-4 py-3.5">
            <p className="m-0 flex-1 text-sm text-fg-2">
              {detailQuery.isPending
                ? 'Loading the run…'
                : detailQuery.isError
                  ? `The run could not be loaded. ${queryErrorMessage(detailQuery.error)}`
                  : 'This trace has no engine run.'}
            </p>
            <CloseButton onClick={onClose} />
          </div>
        )}
      </div>
    </aside>
  );
}

function CloseButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label="Close panel"
      className="flex rounded p-0.5 text-fg-3 hover:bg-hover hover:text-fg"
      onClick={onClick}
    >
      <X aria-hidden="true" className="h-4 w-4" strokeWidth={1.5} />
    </button>
  );
}

function RunDetails({
  engine,
  failure,
  onClose,
  projectId,
  readOnly,
  returnTo,
  startedAt,
  traceId,
}: {
  engine: EngineTraceInfo;
  failure?: EngineFailureSummary;
  onClose: () => void;
  projectId?: string;
  readOnly: boolean;
  returnTo: string;
  startedAt: string;
  traceId: string;
}) {
  const status = engine.status;
  const live = Boolean(status && !isTerminalEngineStatus(status));
  const pendingWork = useEnginePendingWork(live ? engine.run_id : undefined, status);
  const historyQuery = useQuery({
    queryKey: ['engineRunHistory', engine.run_id, 'panel'],
    queryFn: () => fetchEngineRunHistory(engine.run_id, { limit: HISTORY_PAGE_LIMIT }),
    refetchInterval: (query) =>
      live && !readOnly && !stopsEnginePolling(query.state.error) ? ENGINE_RUNS_POLL_MS : false,
  });
  const waitState = live ? (pendingWork.data?.current_wait ?? engine.wait_state) : undefined;
  const openTrace = (
    <Link
      className={`${ACTION_CLASS} border-line-strong text-fg`}
      state={{ returnTo }}
      to={buildProjectPath(`/traces/${traceId}`, projectId)}
    >
      Open trace
    </Link>
  );

  return (
    <>
      <section className="flex flex-col gap-2.5 border-b border-line px-4 py-3.5">
        <div className="flex items-center gap-2">
          <h2 className="m-0 min-w-0 flex-1 truncate font-mono text-sm font-medium text-fg">
            {engine.definition_name}{' '}
            <span className="text-fg-3">{engine.definition_version}</span>
          </h2>
          {status ? <StatusPill className="text-xs" status={status} /> : null}
          <CloseButton onClick={onClose} />
        </div>
        <dl className="m-0 grid grid-cols-[96px_minmax(0,1fr)] gap-x-3 gap-y-1 font-mono text-xs">
          <dt className="text-fg-3">instance key</dt>
          <dd className="m-0 [overflow-wrap:anywhere]">{engine.instance_key ?? '—'}</dd>
          <dt className="text-fg-3">run id</dt>
          <dd className="m-0 [overflow-wrap:anywhere]">{engine.run_id}</dd>
          <dt className="text-fg-3">started</dt>
          <dd className="m-0">
            <DateTime value={startedAt} />
          </dd>
          {engine.projection_state !== 'up_to_date' ? (
            <>
              <dt className="text-fg-3">projection</dt>
              <dd className="m-0 text-warn">{formatProjectionStateLabel(engine.projection_state)}</dd>
            </>
          ) : null}
        </dl>
        {readOnly || !status ? (
          <div className="flex flex-wrap gap-2">{openTrace}</div>
        ) : (
          <EngineRunControls runId={engine.run_id} status={status} traceId={traceId}>
            {(controls) => (
              <div className="flex flex-wrap gap-2">
                {controls.enabled.signal ? (
                  <button
                    type="button"
                    className={`${ACTION_CLASS} border-accent font-medium text-accent`}
                    disabled={controls.busy}
                    onClick={controls.openSignal}
                  >
                    Send signal
                  </button>
                ) : null}
                {openTrace}
                <span className="flex-1" />
                {controls.enabled.cancel ? (
                  <button
                    type="button"
                    className={`${ACTION_CLASS} border-err-line text-err`}
                    disabled={controls.busy}
                    onClick={() => controls.confirm('cancel')}
                  >
                    Cancel run
                  </button>
                ) : null}
              </div>
            )}
          </EngineRunControls>
        )}
      </section>

      <div className="flex flex-col gap-3.5 px-4 py-3.5">
        {waitState?.kind ? (
          <CurrentWait
            events={historyQuery.data?.events ?? []}
            historyComplete={historyQuery.data?.has_more === false}
            pendingWork={pendingWork.data}
            waitState={waitState}
          />
        ) : failure ? (
          <StateBox label="Failure" tone="err" title="Failed">
            <span className="font-mono text-xs">{failure.error_code}</span>
            <p className={NOTE_CLASS}>{failure.error_message}</p>
          </StateBox>
        ) : null}
        <RunHistory query={historyQuery} />
      </div>
    </>
  );
}

function StateBox({
  children,
  label,
  title,
  tone,
}: {
  children: ReactNode;
  label: string;
  title: string;
  tone: 'warn' | 'err';
}) {
  return (
    <section
      aria-label={label}
      className={`flex flex-col gap-1 rounded-[3px] border px-3 py-2.5 ${
        tone === 'err' ? 'border-err-line bg-err-bg' : 'border-warn-line bg-warn-bg'
      }`}
    >
      <h3 className={`m-0 text-[13px] font-medium ${TONE_CLASS[tone]}`}>{title}</h3>
      {children}
    </section>
  );
}

function CurrentWait({
  events,
  historyComplete,
  pendingWork,
  waitState,
}: {
  events: readonly EngineHistoryEvent[];
  historyComplete: boolean;
  pendingWork?: EnginePendingWorkResponse;
  waitState: EngineWaitState;
}) {
  const summary = describeEngineWaitState(waitState);
  if (!summary) {
    return null;
  }
  const now = new Date();
  const startedAt = findWaitStart(events, waitState, historyComplete);
  const dueAt = waitState.kind === 'timer' ? waitState.due_at : undefined;
  const activity =
    waitState.kind === 'activity'
      ? pendingWork?.activities.find((item) => item.activity_key === waitState.activity_key)
      : undefined;
  const otherTimers = waitState.kind === 'timer' ? [] : (pendingWork?.timers ?? []);

  return (
    <StateBox
      label="Current wait"
      title={summary.heading}
      tone={isQuarantineWait(waitState) ? 'err' : 'warn'}
    >
      <span className="font-mono text-xs [overflow-wrap:anywhere]">
        {engineWaitTargetName(waitState) ?? summary.detail}
      </span>
      {startedAt ? (
        <p className={NOTE_CLASS}>
          Waiting since <DateTime value={startedAt} />, {formatRelativeTime(startedAt, now)}.
        </p>
      ) : null}
      {dueAt ? (
        <p className={NOTE_CLASS}>
          The timer is due at <DateTime value={dueAt} />, {formatRelativeTime(dueAt, now)}.
        </p>
      ) : null}
      {activity ? <p className={NOTE_CLASS}>{describePendingActivity(activity, now)}</p> : null}
      {otherTimers.map((timer) => (
        <p key={timer.inbox_id} className={NOTE_CLASS}>
          Timer <span className="font-mono">{timer.timer_key}</span> is due at{' '}
          <DateTime value={timer.available_at} />.
        </p>
      ))}
    </StateBox>
  );
}

function RunHistory({ query }: { query: UseQueryResult<EngineRunHistoryResponse> }) {
  const page = query.data;
  const events = page?.events ?? [];

  return (
    <section aria-label="History" className="flex flex-col gap-2">
      <div className="flex items-baseline">
        <h3 className="m-0 flex-1 text-[11px] font-medium uppercase tracking-[0.04em] text-fg-3">
          History
        </h3>
        {page && !page.expired ? (
          <span className="font-mono text-[11px] text-fg-3">
            {plural(events.length, 'event', 'events')}
            {page.has_more ? '+' : ''}
          </span>
        ) : null}
      </div>
      {query.isPending ? (
        <p className={NOTE_CLASS}>Loading history…</p>
      ) : query.isError ? (
        <p className={NOTE_CLASS}>History is unavailable. {queryErrorMessage(query.error)}</p>
      ) : page?.expired ? (
        <p className={NOTE_CLASS}>History expired. Retained history for this run has been purged.</p>
      ) : events.length === 0 ? (
        <p className={NOTE_CLASS}>No retained history events.</p>
      ) : (
        <ol className="m-0 flex list-none flex-col gap-[7px] p-0 font-mono text-xs">
          {events.map((event, index) => (
            <HistoryRow key={event.id} event={event} previous={events[index - 1]} />
          ))}
        </ol>
      )}
      {page?.has_more ? (
        <p className={NOTE_CLASS}>
          This shows the first {events.length} events. Open the trace for the full history.
        </p>
      ) : null}
    </section>
  );
}

/** One event; the time is absolute for the first and an offset from the previous event after it. */
function HistoryRow({
  event,
  previous,
}: {
  event: EngineHistoryEvent;
  previous?: EngineHistoryEvent;
}) {
  const line = describeEngineHistoryEvent(event);
  return (
    <li className="grid grid-cols-[minmax(22px,auto)_minmax(0,1fr)_auto] items-baseline gap-2">
      <span className={line.tone === 'default' ? 'text-fg-3' : TONE_CLASS[line.tone]}>
        {event.sequence_no}
      </span>
      <span className={`[overflow-wrap:anywhere] ${TONE_CLASS[line.tone]}`}>
        {line.label}
        {line.detail ? (
          <span className={line.tone === 'default' ? 'text-fg-2' : undefined}> {line.detail}</span>
        ) : null}
      </span>
      {previous ? (
        <span className="text-fg-3" title={formatTimestamp(event.created_at)}>
          +{formatDuration(Date.parse(event.created_at) - Date.parse(previous.created_at))}
        </span>
      ) : (
        <DateTime className="text-fg-3" value={event.created_at} />
      )}
    </li>
  );
}
