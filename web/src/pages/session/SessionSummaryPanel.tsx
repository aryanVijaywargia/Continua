import type { ReactNode } from 'react';
import type { Session, SessionNarrativeTrace } from '../../api/client';
import { CopyButton } from '../../components/CopyButton';
import { DateTime } from '../../components/ui/DateTime';
import {
  formatCost,
  formatDateTime,
  formatDuration,
  formatTokens,
  recordedName,
  shortId,
} from '../../utils/format';
import { indentedJson } from '../../utils/safeJson';
import { isUsageUnverified } from './sessionDisplay';
import {
  buildAxisTicks,
  buildTurnMarkers,
  findLongestWait,
  type SessionTimeRange,
} from './sessionTurns';

interface FeedbackItem {
  score?: string | number;
  text: string;
  trace?: string;
  user?: string;
  when?: string;
}

const MARKER_TONE: Record<SessionNarrativeTrace['status'], string> = {
  COMPLETED: 'bg-fg-2',
  FAILED: 'bg-err',
  RUNNING: 'bg-accent',
};

/**
 * The session side panel: when each turn ran, what each turn cost, and the
 * session's attributes and recorded feedback.
 */
export function SessionSummaryPanel({
  range,
  session,
  stacked,
  totalTraceCount,
  traces,
}: {
  range: SessionTimeRange | null;
  session: Session;
  /** The open copilot takes the room beside the turns, so the panel goes under them below 1536px. */
  stacked: boolean;
  totalTraceCount: number;
  /** The loaded turns, oldest first. */
  traces: SessionNarrativeTrace[];
}) {
  const partial =
    traces.length < totalTraceCount ? (
      <p className="text-xs text-fg-3">
        The first {traces.length} of {totalTraceCount} turns.
      </p>
    ) : null;

  return (
    <aside
      aria-label="Session summary"
      className={`flex flex-col gap-5 border-t border-line bg-panel p-4 ${
        stacked
          ? '2xl:w-[320px] 2xl:shrink-0 2xl:border-l 2xl:border-t-0'
          : 'lg:w-[320px] lg:shrink-0 lg:border-l lg:border-t-0'
      }`}
    >
      {traces.length > 0 && range ? (
        <TurnsInTime range={range} traces={traces} note={partial} />
      ) : null}
      {traces.length > 0 ? <CostByTurn traces={traces} note={partial} /> : null}
      <Attributes range={range} session={session} />
      <Feedback session={session} />
    </aside>
  );
}

function PanelSection({ children, title }: { children: ReactNode; title: string }) {
  return (
    <section className="flex flex-col gap-2.5">
      <h2 className="m-0 text-[11px] font-medium uppercase tracking-[0.04em] text-fg-3">{title}</h2>
      {children}
    </section>
  );
}

function TurnsInTime({
  note,
  range,
  traces,
}: {
  note: ReactNode;
  range: SessionTimeRange;
  traces: SessionNarrativeTrace[];
}) {
  const markers = buildTurnMarkers(traces, range);
  const wait = findLongestWait(traces);

  return (
    <PanelSection title="Turns in time">
      <div
        role="img"
        aria-label={`${traces.length} ${traces.length === 1 ? 'turn' : 'turns'} from ${formatDateTime(
          range.startedAt
        )} to ${formatDateTime(range.lastActivityAt)}`}
        className="relative h-[26px] rounded-[4px] bg-hover"
      >
        {markers.map((marker) => (
          <span
            key={marker.turn}
            title={`Turn ${marker.turn} · ${formatDateTime(marker.startedAt)}`}
            className={`absolute top-[5px] h-4 rounded-[2px] ${MARKER_TONE[marker.status]}`}
            style={{
              left: `min(${marker.leftPercent}%, calc(100% - 4px))`,
              width: `max(4px, ${marker.widthPercent}%)`,
            }}
          />
        ))}
      </div>
      <div className="flex justify-between font-mono text-[11px] text-fg-3">
        {buildAxisTicks(range).map((tick, index) => (
          <span key={index}>{tick}</span>
        ))}
      </div>
      {wait ? (
        <p className="m-0 text-xs text-fg-2">
          The longest wait was {formatDuration(wait.waitMs)}, between turn {wait.fromTurn} and
          turn {wait.toTurn}.
        </p>
      ) : null}
      {note}
    </PanelSection>
  );
}

function CostByTurn({ note, traces }: { note: ReactNode; traces: SessionNarrativeTrace[] }) {
  const unverified = isUsageUnverified(
    traces.flatMap((trace) => [trace.total_tokens_in, trace.total_tokens_out, trace.total_cost_usd])
  );
  const totalCost = traces.reduce((sum, trace) => sum + (trace.total_cost_usd ?? 0), 0);

  return (
    <PanelSection title="Cost by turn">
      {unverified ? (
        <p className="m-0 text-xs text-fg-3">
          These turns recorded no token or cost usage. A zero can be a default, so it is not shown
          as a measured cost.
        </p>
      ) : (
        <>
          <div aria-hidden="true" className="flex h-2 gap-0.5">
            {traces.map((trace) =>
              trace.total_cost_usd ? (
                <span
                  key={trace.id}
                  className={`rounded-[2px] ${trace.status === 'FAILED' ? 'bg-err' : 'bg-bar'}`}
                  style={{ flex: `${trace.total_cost_usd / totalCost} 1 0` }}
                />
              ) : null
            )}
          </div>
          <dl className="m-0 grid max-h-72 grid-cols-[minmax(0,1fr)_auto_auto] gap-x-4 gap-y-1.5 overflow-auto font-mono text-xs">
            {traces.map((trace, index) => (
              <div key={trace.id} className="contents">
                <dt className={trace.status === 'FAILED' ? 'text-err' : 'text-fg-2'}>
                  Turn {index + 1}
                </dt>
                <dd className="m-0 text-fg-2">
                  {formatTokens((trace.total_tokens_in ?? 0) + (trace.total_tokens_out ?? 0))} tok
                </dd>
                <dd className="m-0 text-right text-fg">{formatCost(trace.total_cost_usd ?? 0)}</dd>
              </div>
            ))}
          </dl>
        </>
      )}
      {note}
    </PanelSection>
  );
}

function Attributes({ range, session }: { range: SessionTimeRange | null; session: Session }) {
  const metadataEntries = Object.entries(session.metadata ?? {});

  return (
    <PanelSection title="Attributes">
      <dl className="m-0 grid grid-cols-[110px_minmax(0,1fr)] gap-x-3 gap-y-1.5 font-mono text-xs">
        <Attribute label="session_id">
          <span className="flex flex-wrap items-center gap-2">
            <span title={session.id}>{shortId(session.id)}</span>
            <CopyButton
              aria-label="Copy session ID"
              value={session.id}
              idleLabel="Copy"
              successLabel="Copied"
              className="!rounded-[3px] !border-line !bg-transparent !px-1.5 !py-0 !font-sans !text-[11px] !text-fg-2"
            />
          </span>
        </Attribute>
        <Attribute label="external_id">{session.external_id}</Attribute>
        {recordedName(session.name) ? <Attribute label="name">{session.name}</Attribute> : null}
        <Attribute label="user">
          {session.user_id ?? <span className="font-sans text-warn">Not recorded</span>}
        </Attribute>
        <Attribute label="started">
          <DateTime value={range?.startedAt} />
        </Attribute>
        <Attribute label="last_activity">
          <DateTime value={range?.lastActivityAt} />
        </Attribute>
        <Attribute label="ingested">
          <DateTime value={session.created_at} />
        </Attribute>
        {metadataEntries.map(([key, value]) => (
          <Attribute key={key} label={key}>
            <span className="block max-h-40 overflow-auto whitespace-pre-wrap">
              {typeof value === 'string' ? value : indentedJson(value)}
            </span>
          </Attribute>
        ))}
      </dl>
    </PanelSection>
  );
}

function Attribute({ children, label }: { children: ReactNode; label: string }) {
  return (
    <>
      <dt className="min-w-0 break-words text-fg-3">{label}</dt>
      <dd className="m-0 min-w-0 break-words text-fg">{children}</dd>
    </>
  );
}

function Feedback({ session }: { session: Session }) {
  const items = getFeedbackItems(session);
  if (items.length === 0) {
    return null;
  }

  return (
    <PanelSection title="Feedback">
      <ul className="m-0 flex flex-col gap-2">
        {items.map((item, index) => (
          <li
            key={`${item.text}-${index}`}
            className="rounded-[3px] border border-line bg-ground px-3 py-2"
          >
            <div className="mb-1 flex flex-wrap items-center gap-2 text-[11px]">
              {item.score != null ? (
                <span
                  className={`font-mono font-medium ${
                    isPositiveFeedback(item.score) ? 'text-ok' : 'text-err'
                  }`}
                >
                  {String(item.score)}
                </span>
              ) : null}
              <span className="font-mono text-fg-2">
                {item.user || session.user_id || 'anonymous'}
              </span>
              {item.when ? <span className="text-fg-3">{item.when}</span> : null}
            </div>
            <p className="m-0 text-xs leading-5 text-fg">{item.text}</p>
            {item.trace ? (
              <p className="m-0 mt-1 truncate font-mono text-[11px] text-accent">{item.trace}</p>
            ) : null}
          </li>
        ))}
      </ul>
    </PanelSection>
  );
}

function getFeedbackItems(session: Session): FeedbackItem[] {
  const metadata = session.metadata;
  if (!metadata) {
    return [];
  }

  const rawFeedback =
    metadata.feedback ?? metadata.feedback_items ?? metadata.ratings ?? metadata.rating;

  if (Array.isArray(rawFeedback)) {
    return rawFeedback
      .map(normalizeFeedbackItem)
      .filter((item): item is FeedbackItem => item !== null);
  }

  const normalizedSingle = normalizeFeedbackItem(rawFeedback);
  if (normalizedSingle) {
    return [normalizedSingle];
  }

  if (typeof metadata.feedback_text === 'string') {
    return [
      {
        score:
          typeof metadata.feedback_score === 'string' ||
          typeof metadata.feedback_score === 'number'
            ? metadata.feedback_score
            : undefined,
        text: metadata.feedback_text,
      },
    ];
  }

  return [];
}

function normalizeFeedbackItem(value: unknown): FeedbackItem | null {
  if (typeof value === 'string') {
    return { text: value };
  }

  if (!value || typeof value !== 'object') {
    return null;
  }

  const record = value as Record<string, unknown>;
  const rawText = record.text ?? record.comment ?? record.message ?? record.feedback;
  if (typeof rawText !== 'string' || rawText.trim() === '') {
    return null;
  }

  return {
    score:
      typeof record.score === 'string' || typeof record.score === 'number'
        ? record.score
        : typeof record.rating === 'string' || typeof record.rating === 'number'
          ? record.rating
          : undefined,
    text: rawText,
    trace: typeof record.trace === 'string' ? record.trace : undefined,
    user: typeof record.user === 'string' ? record.user : undefined,
    when: typeof record.when === 'string' ? record.when : undefined,
  };
}

function isPositiveFeedback(score: string | number): boolean {
  if (typeof score === 'number') {
    return score >= 0;
  }
  return !/negative|bad|fail|thumbs\s*down|down/i.test(score);
}
