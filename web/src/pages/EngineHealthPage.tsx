import { useQuery } from '@tanstack/react-query';
import { useEffect, useId, type ReactNode } from 'react';
import { Link, Navigate, useLocation } from 'react-router-dom';
import {
  AlertTriangle,
  ArrowUpRight,
  Check,
  CircleAlert,
  Minus,
  PowerOff,
  RefreshCw,
  X,
  type LucideIcon,
} from 'lucide-react';
import {
  ApiError,
  isAuthError,
  isEngineApiDisabled,
  type EngineHealthResponse,
} from '../api/client';
import { useRuntimeAuth } from '../auth/runtime';
import { AuthErrorBanner } from '../components/AuthErrorBanner';
import { StaleNotice } from '../components/DataState';
import { Btn } from '../components/DebuggerKit';
import { DateTime } from '../components/ui/DateTime';
import { PageHeader } from '../components/ui/PageHeader';
import {
  describeEngineStatus,
  engineHealthQueryOptions,
  type EngineStatus,
  type EngineStatusTone,
} from '../components/ui/engineStatus';
import {
  buildProjectPath,
  getProjectIdFromSearchParams,
} from '../utils/projectSearchParams';
import { EngineProjectionRepair, PROJECTION_REPAIR_ID } from './EngineProjectionRepair';

const ENGINE_HEALTH_ROUTE = '/tools/engine-health';
const ENGINE_HEALTH_PATH = '/v1/engine/health';
const ENABLE_ENGINE_API_DOCS_URL = 'https://www.continua.in/docs/debugger/engine-runs';
const POLL_INTERVAL_MS = 5000;

const PRIMARY_LINK_CLASS =
  'inline-flex h-7 items-center justify-center gap-1.5 rounded-md bg-fg px-2.5 text-xs font-semibold text-ground';
const SECONDARY_LINK_CLASS =
  'inline-flex h-7 items-center justify-center gap-1.5 rounded-md border border-line-strong bg-panel px-2.5 text-xs font-medium text-fg hover:bg-hover';

const HEALTH_PILLS: Record<EngineStatusTone, { className: string; icon: LucideIcon }> = {
  ok: { className: 'border-line-strong text-ok', icon: Check },
  warn: { className: 'border-warn-line bg-warn-bg text-warn', icon: AlertTriangle },
  err: { className: 'border-err-line bg-err-bg text-err', icon: X },
  off: { className: 'border-line-strong text-fg-3', icon: Minus },
};

const CELL_CLASS = 'border-b border-line px-2.5 py-[9px]';

/** The old projection repair URL: repair is now a section of Engine health. */
export function EngineProjectionRepairRedirect() {
  const { search } = useLocation();
  return (
    <Navigate
      replace
      to={{ pathname: ENGINE_HEALTH_ROUTE, search, hash: `#${PROJECTION_REPAIR_ID}` }}
    />
  );
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Unknown error';
}

function describeAge(updatedAtMs: number, nowMs: number): string {
  const minutes = Math.floor(Math.max(0, nowMs - updatedAtMs) / 60_000);
  if (minutes < 1) {
    return 'less than a minute';
  }
  if (minutes < 60) {
    return minutes === 1 ? '1 minute' : `${minutes} minutes`;
  }
  const hours = Math.floor(minutes / 60);
  return hours === 1 ? '1 hour' : `${hours} hours`;
}

function HealthPill({ status }: { status: EngineStatus }) {
  const { className, icon: Icon } = HEALTH_PILLS[status.tone];
  return (
    <span
      data-tone={status.tone}
      className={`inline-flex items-center gap-1.5 whitespace-nowrap rounded-[3px] border px-2 py-0.5 text-xs font-medium ${className}`}
    >
      <Icon aria-hidden="true" className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
      {status.short}
    </span>
  );
}

function StateCard({
  children,
  icon,
  state,
  title,
  tone,
}: {
  children: ReactNode;
  icon: ReactNode;
  state: 'capability-disabled' | 'request-failed';
  title: string;
  tone: 'muted' | 'error';
}) {
  return (
    <section
      data-state={state}
      role={tone === 'error' ? 'alert' : undefined}
      className="rounded-[3px] border border-line bg-panel p-6"
    >
      <div className="flex items-start gap-3.5">
        <span
          className={`inline-flex h-[34px] w-[34px] shrink-0 items-center justify-center rounded-[3px] ${
            tone === 'error' ? 'bg-err-bg text-err' : 'bg-code text-fg-2'
          }`}
        >
          {icon}
        </span>
        <div className="min-w-0 flex-1">
          <h2 className="m-0 text-sm font-semibold text-fg">{title}</h2>
          {children}
        </div>
      </div>
    </section>
  );
}

function HealthSection({
  children,
  staleAge,
  title,
}: {
  children: ReactNode;
  staleAge?: string;
  title: string;
}) {
  const headingId = useId();
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2.5">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <h2
          id={headingId}
          className="m-0 text-[11px] font-medium uppercase tracking-[0.06em] text-fg-3"
        >
          {title}
        </h2>
        {staleAge ? <StaleNotice age={`${staleAge} old`} /> : null}
      </div>
      <div className={staleAge ? 'opacity-75' : undefined}>{children}</div>
    </section>
  );
}

function Metric({
  label,
  tone = 'ok',
  unit,
  value,
}: {
  label: string;
  tone?: 'ok' | 'warn';
  unit?: string;
  value: number;
}) {
  return (
    <div data-state={tone} className="py-3 pr-3">
      <dt className="text-xs text-fg-2">{label}</dt>
      <dd
        className={`m-0 font-mono text-2xl tabular-nums ${tone === 'warn' ? 'text-warn' : 'text-fg'}`}
      >
        {value}
        {unit ? <span className="text-xs text-fg-3"> {unit}</span> : null}
      </dd>
    </div>
  );
}

function WorkersTable({ workers }: { workers: EngineHealthResponse['workers'] }) {
  if (workers.length === 0) {
    return (
      <p className="m-0 border-y border-line py-6 text-center text-[13px] text-fg-3">
        No workers have claimed engine work.
      </p>
    );
  }
  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-[520px] table-fixed border-separate border-spacing-0 text-left">
        <thead className="text-[11px] text-fg-3">
          <tr>
            <th scope="col" className="w-[40%] border-b border-line-strong py-[7px] pr-2.5 font-medium">
              Worker
            </th>
            <th scope="col" className="w-[20%] border-b border-line-strong px-2.5 py-[7px] font-medium">
              Status
            </th>
            <th scope="col" className="w-[15%] border-b border-line-strong px-2.5 py-[7px] font-medium">
              Leases
            </th>
            <th
              scope="col"
              className="w-[25%] border-b border-line-strong px-2.5 py-[7px] text-right font-medium"
            >
              Last claim
            </th>
          </tr>
        </thead>
        <tbody>
          {workers.map((worker) => {
            const active = worker.status === 'active';
            return (
              <tr key={worker.id} data-state={worker.status} className={active ? undefined : 'bg-err-bg'}>
                <th
                  scope="row"
                  title={worker.id}
                  className="truncate border-b border-line py-[9px] pr-2.5 font-mono text-xs font-normal text-fg"
                >
                  {worker.id}
                </th>
                <td className={CELL_CLASS}>
                  <span
                    className={`inline-flex items-center gap-[7px] font-medium ${active ? 'text-accent' : 'text-err'}`}
                  >
                    <span
                      aria-hidden="true"
                      className={`h-2 w-2 rounded-full ${active ? 'bg-accent' : 'bg-err'}`}
                    />
                    {active ? 'Active' : 'Stale'}
                  </span>
                </td>
                <td className={`${CELL_CLASS} font-mono text-xs tabular-nums`}>
                  {worker.active_leases}
                  {worker.expired_leases > 0 ? (
                    <span className="text-err"> · {worker.expired_leases} expired</span>
                  ) : null}
                </td>
                <td className={`${CELL_CLASS} text-right font-mono text-xs text-fg-2`}>
                  <DateTime relative value={worker.last_claim_at} />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function HealthMetrics({
  health,
  staleAge,
}: {
  health: EngineHealthResponse;
  staleAge?: string;
}) {
  return (
    <>
      <HealthSection staleAge={staleAge} title="Projector and queues">
        <dl className="m-0 grid grid-cols-[repeat(auto-fit,minmax(min(140px,100%),1fr))] border-y border-line-strong border-t-[1.5px] border-t-fg">
          <Metric
            label="Projector lag"
            tone={health.projector.lag_rows > 0 ? 'warn' : 'ok'}
            unit="rows"
            value={health.projector.lag_rows}
          />
          <Metric label="Runs catching up" value={health.projector.runs_catching_up} />
          <Metric label="Runs ready" value={health.queues.runs_ready} />
          <Metric label="Activity tasks pending" value={health.queues.activity_tasks_pending} />
          <Metric label="Inbox pending" value={health.queues.inbox_pending} />
        </dl>
      </HealthSection>

      <HealthSection staleAge={staleAge} title="Workers">
        <WorkersTable workers={health.workers} />
      </HealthSection>

      <HealthSection staleAge={staleAge} title="Retention">
        <dl className="m-0 grid grid-cols-[repeat(auto-fit,minmax(min(180px,100%),1fr))] border-y border-line-strong">
          <Metric
            label="Summary-only runs"
            tone={health.retention.summary_only_runs > 0 ? 'warn' : 'ok'}
            value={health.retention.summary_only_runs}
          />
          <Metric label="Journal-expired runs" value={health.retention.journal_expired_runs} />
        </dl>
      </HealthSection>
    </>
  );
}

export function EngineHealthPage() {
  const location = useLocation();
  const projectId = getProjectIdFromSearchParams(new URLSearchParams(location.search));
  const healthQuery = useQuery(engineHealthQueryOptions(projectId, POLL_INTERVAL_MS));
  const health = healthQuery.data;
  const error = healthQuery.error;
  const engineDisabled = isEngineApiDisabled(error);
  // The public demo serves projection dry runs but not engine health, so its 401 here says nothing about repair.
  const isPublicDemo = useRuntimeAuth().public_demo_enabled === true;
  const showRepair = !engineDisabled && (isPublicDemo || !isAuthError(error));
  const scrollToRepair = showRepair && location.hash === `#${PROJECTION_REPAIR_ID}`;
  const healthSettled = !healthQuery.isPending;

  // Wait for the metrics above the section to render, so it does not move after the scroll.
  useEffect(() => {
    if (scrollToRepair && healthSettled) {
      document.getElementById(PROJECTION_REPAIR_ID)?.scrollIntoView({ block: 'start' });
    }
  }, [scrollToRepair, healthSettled]);

  let body: ReactNode = null;
  if (error && isAuthError(error)) {
    body = <AuthErrorBanner message={errorMessage(error)} />;
  } else if (error && engineDisabled) {
    body = (
      <StateCard
        icon={<PowerOff aria-hidden="true" className="h-[17px] w-[17px]" />}
        state="capability-disabled"
        title="Engine health is not enabled on this server"
        tone="muted"
      >
        <p className="mt-1.5 max-w-[520px] text-[12.5px] leading-[1.6] text-fg-2">
          A configuration state, not an error. The engine API is disabled, so there is no
          projector, queue, or worker data to report. Retrying will not change the result.
        </p>
        <div className="mt-3.5 flex flex-wrap gap-2">
          <Link className={PRIMARY_LINK_CLASS} to={buildProjectPath('/traces', projectId)}>
            Back to Traces
          </Link>
          <a
            className={SECONDARY_LINK_CLASS}
            href={ENABLE_ENGINE_API_DOCS_URL}
            rel="noreferrer"
            target="_blank"
          >
            How to enable the engine API
            <ArrowUpRight aria-hidden="true" className="h-3 w-3" />
          </a>
        </div>
        <p className="mt-3.5 font-mono text-[11px] text-fg-3">
          engine api · disabled · returned {error.status}
        </p>
      </StateCard>
    );
  } else if (error) {
    const staleAge = health
      ? describeAge(healthQuery.dataUpdatedAt, healthQuery.errorUpdatedAt || Date.now())
      : undefined;
    const serverAnswered = error instanceof ApiError;
    body = (
      <>
        <StateCard
          icon={<CircleAlert aria-hidden="true" className="h-[17px] w-[17px]" />}
          state="request-failed"
          title="Could not load engine health"
          tone="error"
        >
          <p className="mt-1.5 max-w-[520px] text-[12.5px] leading-[1.6] text-fg-2">
            {serverAnswered
              ? 'The engine API is enabled but the request failed.'
              : 'The request failed before the server answered.'}{' '}
            {staleAge
              ? `The last successful read was ${staleAge} ago, shown below as stale rather than hidden.`
              : 'No successful read is available yet.'}
          </p>
          <div className="mt-3.5 flex flex-wrap gap-2">
            <Btn
              disabled={healthQuery.isFetching}
              kind="primary"
              leadingIcon={RefreshCw}
              size="sm"
              onClick={() => void healthQuery.refetch()}
            >
              Retry
            </Btn>
            <Link className={SECONDARY_LINK_CLASS} to={buildProjectPath('/engine/runs', projectId)}>
              Back to Engine Runs
            </Link>
          </div>
          <p className="mt-3.5 break-words font-mono text-[11px] text-fg-3">
            GET {ENGINE_HEALTH_PATH} · {serverAnswered ? error.status : 'no response'} ·{' '}
            {errorMessage(error)}
          </p>
        </StateCard>
        {health ? <HealthMetrics health={health} staleAge={staleAge} /> : null}
      </>
    );
  } else if (healthQuery.isPending) {
    body = <p className="m-0 py-10 text-center text-[13px] text-fg-3">Loading engine health…</p>;
  } else if (health) {
    body = <HealthMetrics health={health} />;
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        actions={
          health ? (
            <span className="font-mono text-xs text-fg-3">
              Updated <DateTime relative value={health.generated_at} />
            </span>
          ) : null
        }
        description={
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
            {healthSettled ? <HealthPill status={describeEngineStatus(health, error)} /> : null}
            <span>
              {engineDisabled
                ? 'Preview. The engine API is disabled on this server.'
                : 'Preview. Projection repair is now part of this page.'}
            </span>
          </div>
        }
        title="Engine health"
      />
      <div className="min-h-0 flex-1 overflow-auto xl:grid xl:grid-cols-[minmax(0,1fr)_380px]">
        <div
          className={`flex min-w-0 flex-col gap-7 px-5 pb-7 pt-[18px] ${showRepair ? '' : 'xl:col-span-2'}`}
        >
          {body}
        </div>
        {showRepair ? <EngineProjectionRepair projectId={projectId} /> : null}
      </div>
    </div>
  );
}
