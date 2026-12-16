import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { Check, ChevronDown } from 'lucide-react';
import type { Trace } from '../../api/client';
import { DateTime } from '../../components/ui/DateTime';
import { SpanKindTag } from '../../components/ui/SpanKindTag';
import { StepName, TraceName } from '../../components/ui/TraceName';
import { formatCost, formatDuration } from '../../utils/format';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import {
  formatShare,
  OVERVIEW_RANGES,
  type FailureGroup,
  type ModelCost,
  type NameDurations,
  type OverviewRange,
  type StepCoverage,
} from './overviewData';

export function RangePicker({
  onChange,
  value,
}: {
  onChange: (range: OverviewRange) => void;
  value: OverviewRange;
}) {
  return (
    <span className="relative inline-flex items-center">
      <select
        aria-label="Date range"
        value={value}
        onChange={(event) => onChange(event.target.value as OverviewRange)}
        className="h-[30px] cursor-pointer appearance-none rounded-[3px] border border-line-strong bg-panel py-0 pl-2.5 pr-7 text-[13px] text-fg hover:bg-hover"
      >
        {OVERVIEW_RANGES.map((option) => (
          <option key={option.value} value={option.value}>
            {option.label}
          </option>
        ))}
      </select>
      <ChevronDown
        aria-hidden="true"
        className="pointer-events-none absolute right-2 h-3.5 w-3.5 text-fg-3"
      />
    </span>
  );
}

export function KpiCard({
  aside,
  footer,
  label,
  to,
  tone = 'default',
  value,
}: {
  aside?: ReactNode;
  footer?: ReactNode;
  label: string;
  to: string;
  tone?: 'default' | 'err';
  value: ReactNode;
}) {
  const err = tone === 'err';
  return (
    <Link
      to={to}
      className={`flex flex-col gap-1 rounded-[3px] border bg-panel px-3.5 py-3 hover:border-line-strong ${
        err ? 'border-err-line' : 'border-line'
      }`}
    >
      <span className="text-xs text-fg-2">{label}</span>
      <span
        className={`font-mono text-2xl tracking-[-0.02em] ${err ? 'text-err' : 'text-fg'}`}
      >
        {value}
        {aside ? (
          <span className={`ml-2 text-[13px] tracking-normal ${err ? '' : 'text-fg-3'}`}>
            {aside}
          </span>
        ) : null}
      </span>
      {footer ? (
        <span className={`text-xs ${err ? 'text-err' : 'text-fg-3'}`}>{footer}</span>
      ) : null}
    </Link>
  );
}

function PanelHeading({
  aside,
  className = '',
  id,
  subtitle,
  title,
}: {
  aside?: ReactNode;
  className?: string;
  id: string;
  subtitle?: string;
  title: string;
}) {
  return (
    <div className={`flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5 ${className}`}>
      <h2 id={id} className="m-0 text-[13px] font-semibold text-fg">
        {title}
      </h2>
      {subtitle ? <span className="flex-1 text-xs text-fg-3">{subtitle}</span> : null}
      {aside ? <span className="ml-auto">{aside}</span> : null}
    </div>
  );
}

function Panel({
  aside,
  children,
  id,
  subtitle,
  title,
}: {
  aside?: ReactNode;
  children: ReactNode;
  id: string;
  subtitle?: string;
  title: string;
}) {
  return (
    <section
      aria-labelledby={id}
      className="flex flex-col gap-2.5 rounded-[3px] border border-line bg-panel px-4 py-3"
    >
      <PanelHeading aside={aside} id={id} subtitle={subtitle} title={title} />
      {children}
    </section>
  );
}

function PanelNote({ children }: { children: ReactNode }) {
  return <p className="m-0 text-[11.5px] leading-5 text-fg-3">{children}</p>;
}

function PanelMessage({ children }: { children: ReactNode }) {
  return <p className="m-0 py-1 text-[12.5px] text-fg-3">{children}</p>;
}

function TextLink({ children, to }: { children: ReactNode; to: string }) {
  return (
    <Link to={to} className="text-xs text-accent hover:underline">
      {children}
    </Link>
  );
}

export type AttentionState =
  | { kind: 'loading' }
  | { kind: 'error' }
  | { kind: 'clear' }
  | { kind: 'groups'; groups: FailureGroup[]; notes: string[] };

export function NeedsAttention({
  allLink,
  groupLink,
  state,
}: {
  allLink: string;
  groupLink: (group: FailureGroup) => string;
  state: AttentionState;
}) {
  const maxCount =
    state.kind === 'groups' ? Math.max(...state.groups.map((group) => group.traceCount), 1) : 1;

  return (
    <section
      aria-labelledby="overview-attention"
      className="rounded-[3px] border border-line bg-panel"
    >
      <PanelHeading
        aside={<TextLink to={allLink}>All failures</TextLink>}
        className="px-4 pb-2 pt-3"
        id="overview-attention"
        subtitle="Failures are grouped by the step that failed"
        title="Needs attention"
      />
      {state.kind === 'loading' ? (
        <div className="px-4 pb-3">
          <PanelMessage>Checking for failures…</PanelMessage>
        </div>
      ) : state.kind === 'error' ? (
        <div className="px-4 pb-3">
          <PanelMessage>Could not load failures. This is not a recorded zero.</PanelMessage>
        </div>
      ) : state.kind === 'clear' ? (
        <div className="flex items-center gap-2 px-4 pb-3.5 pt-1 text-[13px] text-fg-2">
          <Check aria-hidden="true" className="h-4 w-4 text-ok" strokeWidth={2} />
          No failed traces and no failed steps in this range.
        </div>
      ) : state.groups.length === 0 ? (
        <div className="px-4 pb-3">
          {state.notes.map((note) => (
            <PanelNote key={note}>{note}</PanelNote>
          ))}
        </div>
      ) : (
        <>
          <div className="overflow-x-auto">
            <table className="w-full min-w-[560px] table-fixed border-separate border-spacing-0 text-left">
              <thead>
                <tr className="text-[11px] text-fg-3">
                  <th scope="col" className="w-[26%] border-b border-line py-[7px] pl-4 pr-2 font-medium">
                    Failing step
                  </th>
                  <th scope="col" className="w-[40%] border-b border-line px-2 py-[7px] font-medium">
                    Error
                  </th>
                  <th scope="col" className="w-[20%] border-b border-line px-2 py-[7px] font-medium">
                    Traces
                  </th>
                  <th scope="col" className="w-[14%] border-b border-line py-[7px] pl-2 pr-4 text-right font-medium">
                    Last seen
                  </th>
                </tr>
              </thead>
              <tbody className="font-mono text-xs [&>tr:last-child>*]:border-b-0">
                {state.groups.map((group) => (
                  <tr key={group.key}>
                    <th scope="row" className="overflow-hidden border-b border-line py-[9px] pl-4 pr-2 font-normal">
                      <Link
                        to={groupLink(group)}
                        title={
                          group.step
                            ? `Traces with failures that mention ${group.step}`
                            : 'Traces with failures'
                        }
                        className="flex min-w-0 items-center gap-2 text-fg hover:text-accent"
                      >
                        <SpanKindTag kind={group.kind ?? 'trace'} />
                        <span className="truncate">
                          {/* A group without a step kind is named by its trace. */}
                          {group.kind ? <StepName name={group.step} /> : <TraceName name={group.step} />}
                        </span>
                      </Link>
                    </th>
                    <td className="overflow-hidden border-b border-line px-2 py-[9px]">
                      {group.error ? (
                        <span className="block truncate text-err" title={group.error}>
                          {group.error}
                        </span>
                      ) : (
                        <span className="text-fg-3">
                          {group.kind ? 'No error message recorded' : 'No step recorded a failure'}
                        </span>
                      )}
                    </td>
                    <td className="border-b border-line px-2 py-[9px]">
                      <span className="flex items-center gap-2">
                        <span className="w-[22px] tabular-nums">{group.traceCount}</span>
                        <span className="h-1 flex-1 rounded-sm bg-hover">
                          <span
                            className="block h-1 rounded-sm bg-err"
                            style={{ width: `${(group.traceCount / maxCount) * 100}%` }}
                          />
                        </span>
                      </span>
                    </td>
                    <td className="border-b border-line py-[9px] pl-2 pr-4 text-right text-fg-2">
                      <DateTime relative value={group.lastSeen} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {state.notes.length > 0 ? (
            <div className="border-t border-line px-4 py-2">
              {state.notes.map((note) => (
                <PanelNote key={note}>{note}</PanelNote>
              ))}
            </div>
          ) : null}
        </>
      )}
    </section>
  );
}

export function DurationByName({
  message,
  note,
  rows,
}: {
  /** Shown in place of the rows, e.g. when the traces did not load. */
  message?: string;
  note?: string;
  rows: NameDurations[] | undefined;
}) {
  const maxP95 = Math.max(...(rows ?? []).map((row) => row.p95), 1);

  return (
    <Panel
      id="overview-duration"
      subtitle="p50 is the dark part of each bar, p95 is the full bar"
      title="Duration by trace"
    >
      {message ? (
        <PanelMessage>{message}</PanelMessage>
      ) : rows === undefined ? (
        <PanelMessage>Loading traces…</PanelMessage>
      ) : rows.length === 0 ? (
        <PanelMessage>
          No trace in range has an end time yet, so no duration can be derived.
        </PanelMessage>
      ) : (
        <ul aria-label="Duration by trace name" className="m-0 flex list-none flex-col gap-2 p-0">
          {rows.map((row) => (
            <li
              key={row.name}
              title={`${row.count} completed ${row.count === 1 ? 'trace' : 'traces'}`}
              className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1 font-mono text-xs sm:grid-cols-[minmax(96px,190px)_minmax(0,1fr)_auto]"
            >
              <span className="truncate text-fg">
                <TraceName name={row.name} />
              </span>
              <span className="order-last col-span-2 h-2 sm:order-none sm:col-span-1">
                <span
                  className="block h-2 min-w-[4px] rounded-sm bg-bar"
                  style={{ width: `${(row.p95 / maxP95) * 100}%` }}
                >
                  <span
                    className="block h-2 rounded-sm bg-fg-2"
                    style={{ width: `${(row.p50 / row.p95) * 100}%` }}
                  />
                </span>
              </span>
              <span className="text-right text-fg-2">
                {formatDuration(row.p50)} · {formatDuration(row.p95)}
              </span>
            </li>
          ))}
        </ul>
      )}
      {note ? <PanelNote>{note}</PanelNote> : null}
    </Panel>
  );
}

export interface RunningRow {
  trace: Trace;
  steps?: number;
}

/** Time since a running trace started, in whole units: "48s", "2m 08s", "2h 14m". */
function formatElapsed(ms: number): string {
  return ms < 60_000 ? `${Math.max(Math.floor(ms / 1000), 0)}s` : formatDuration(ms);
}

/** Engine runs that wait (on a timer, signal, or queue) rather than execute. */
function isWaiting(trace: Trace): boolean {
  const status = trace.engine?.status;
  return status !== undefined && status !== 'RUNNING';
}

export function RunningNow({
  moreLink,
  now,
  projectId,
  returnTo,
  rows,
  state,
  total,
}: {
  moreLink?: string;
  now: number;
  projectId?: string;
  returnTo: string;
  rows: RunningRow[];
  state: 'loading' | 'error' | 'ready';
  total?: number;
}) {
  return (
    <Panel
      aside={<span className="font-mono text-xs text-fg-3">{total ?? '—'}</span>}
      id="overview-running"
      title="Running now"
    >
      {state === 'loading' ? (
        <PanelMessage>Loading running traces…</PanelMessage>
      ) : state === 'error' ? (
        <PanelMessage>Could not load running traces.</PanelMessage>
      ) : rows.length === 0 ? (
        <PanelMessage>No trace in range is running.</PanelMessage>
      ) : (
        <ul className="m-0 flex list-none flex-col gap-2.5 p-0">
          {rows.map(({ steps, trace }) => {
            const waiting = isWaiting(trace);
            const elapsed = formatElapsed(now - Date.parse(trace.started_at));
            return (
              <li key={trace.id} className="flex items-center gap-2.5 font-mono text-xs">
                <span
                  aria-hidden="true"
                  className={`h-[7px] w-[7px] shrink-0 rounded-full ${waiting ? 'bg-warn' : 'bg-accent'}`}
                />
                <Link
                  to={appendProjectToPath(`/traces/${trace.id}`, projectId)}
                  state={{ returnTo }}
                  className="min-w-0 flex-1 truncate text-fg hover:text-accent"
                >
                  <TraceName name={trace.name} />
                </Link>
                <span className={`shrink-0 ${waiting ? 'text-warn' : 'text-fg-2'}`}>
                  {waiting
                    ? `${trace.engine?.status?.toLowerCase()} · ${elapsed}`
                    : steps === undefined
                      ? elapsed
                      : `${elapsed} · ${steps} ${steps === 1 ? 'step' : 'steps'}`}
                </span>
              </li>
            );
          })}
        </ul>
      )}
      {moreLink ? (
        <span>
          <TextLink to={moreLink}>All {total} running traces</TextLink>
        </span>
      ) : null}
    </Panel>
  );
}

export function CostByModel({
  message,
  models,
  note,
}: {
  message?: string;
  models: ModelCost[] | undefined;
  note?: string;
}) {
  const max = Math.max(...(models ?? []).map((item) => item.costUsd), 0);

  return (
    <Panel id="overview-cost" title="Cost by model">
      {message ? (
        <PanelMessage>{message}</PanelMessage>
      ) : models === undefined ? (
        <PanelMessage>Loading steps…</PanelMessage>
      ) : models.length === 0 ? (
        <PanelMessage>No step recorded a cost.</PanelMessage>
      ) : (
        <ul className="m-0 flex list-none flex-col gap-[9px] p-0">
          {models.map((item) => (
            <li key={item.model ?? ''} className="flex flex-col gap-1 font-mono text-xs">
              <span className="flex gap-3">
                <span className={`min-w-0 flex-1 truncate ${item.model ? 'text-fg' : 'text-fg-3'}`}>
                  {item.model ?? 'model not recorded'}
                </span>
                <span className="text-fg-2">{formatCost(item.costUsd)}</span>
              </span>
              <span
                className="h-1 rounded-sm bg-kind-llm"
                style={{ width: `${(item.costUsd / max) * 100}%` }}
              />
            </li>
          ))}
        </ul>
      )}
      {note ? <PanelNote>{note}</PanelNote> : null}
    </Panel>
  );
}

export function DataCoverage({
  coverage,
  message,
  note,
}: {
  coverage: StepCoverage | undefined;
  message?: string;
  note?: string;
}) {
  const rows: Array<{ label: string; value: string; warn?: boolean }> = coverage
    ? [
        {
          label: 'LLM steps with token counts',
          value: formatShare(coverage.llmWithTokens, coverage.llmSteps),
        },
        {
          label: 'LLM steps with cost',
          value: formatShare(coverage.llmWithCost, coverage.llmSteps),
        },
        {
          label: 'Steps with truncated payloads',
          value: formatShare(coverage.truncated, coverage.steps),
          warn: coverage.truncated > 0,
        },
      ]
    : [];

  return (
    <Panel id="overview-coverage" title="Data coverage">
      {message ? (
        <PanelMessage>{message}</PanelMessage>
      ) : coverage === undefined ? (
        <PanelMessage>Loading steps…</PanelMessage>
      ) : coverage.steps === 0 ? (
        <PanelMessage>No steps recorded in these traces.</PanelMessage>
      ) : (
        <dl className="m-0 grid grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-1.5 font-mono text-xs">
          {rows.map((row) => (
            <div key={row.label} className="contents">
              <dt className="text-fg-2">{row.label}</dt>
              <dd className={`m-0 text-right ${row.warn ? 'text-warn' : 'text-fg'}`}>{row.value}</dd>
            </div>
          ))}
        </dl>
      )}
      {coverage && coverage.llmSteps === 0 && coverage.steps > 0 ? (
        <PanelNote>No LLM steps in these traces, so token and cost coverage is not known.</PanelNote>
      ) : null}
      {note ? <PanelNote>{note}</PanelNote> : null}
    </Panel>
  );
}
