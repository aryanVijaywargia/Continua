import type { ReactNode } from 'react';
import type { Trace } from '../../api/client';
import { formatCost, formatDateTime, formatDuration } from '../../utils/format';
import { formatCount } from './traceListFormat';
import {
  axisLabels,
  bucketTraces,
  histogramDomain,
  type TraceSampleStats,
} from './traceStats';

const HISTOGRAM_BUCKETS = 48;
const AXIS_LABEL_COUNT = 5;

function formatRate(failed: number, total: number): string {
  const percent = (failed / total) * 100;
  return failed > 0 && percent < 0.1 ? '<0.1%' : `${percent.toFixed(1)}%`;
}

function Kpi({ children, label }: { children: ReactNode; label: string }) {
  return (
    <div>
      <dt className="text-[11px] text-fg-3">{label}</dt>
      <dd className="m-0 font-mono text-lg leading-snug text-fg">{children}</dd>
    </div>
  );
}

/**
 * Traces, failures, p95 duration, cost, and traces over time for the current
 * filters without the view preset. Counts are exact; p95, cost, and the chart
 * come from one API page of up to 200 traces, and say so when that page is
 * not the whole set.
 */
export function TracesKpiStrip({
  failed,
  fromMs,
  now,
  sample,
  searchActive,
  stats,
  toMs,
  total,
}: {
  failed?: number;
  fromMs?: number;
  now: number;
  sample?: Trace[];
  searchActive: boolean;
  stats: TraceSampleStats | null;
  toMs?: number;
  total?: number;
}) {
  const sampled = sample !== undefined && total !== undefined && total > sample.length;
  // A partial sample stops short of the filter start, so the chart starts at its oldest trace.
  const domain = sample
    ? histogramDomain(sample, { fromMs: sampled ? undefined : fromMs, toMs, now })
    : null;

  return (
    <section
      aria-label="Trace summary"
      className="flex flex-wrap items-end gap-x-8 gap-y-4 border-b border-line px-5 py-3.5"
    >
      <dl className="m-0 flex flex-wrap gap-x-7 gap-y-2">
        <Kpi label="Traces">{total === undefined ? '—' : formatCount(total)}</Kpi>
        <Kpi label="Failed">
          {failed === undefined ? (
            '—'
          ) : (
            <span className={failed > 0 ? 'text-err' : undefined}>
              {formatCount(failed)}
              {total ? <span className="ml-1.5 text-xs">{formatRate(failed, total)}</span> : null}
            </span>
          )}
        </Kpi>
        <Kpi label="p95 duration">{formatDuration(stats?.p95DurationMs)}</Kpi>
        <Kpi label="Cost">{stats?.costUsd == null ? '—' : formatCost(stats.costUsd)}</Kpi>
      </dl>
      {sample && domain ? <TraceVolumeChart domain={domain} traces={sample} /> : null}
      {sampled ? (
        <p className="m-0 w-full text-[11px] text-fg-3">
          p95, cost, and the chart use the {searchActive ? 'top' : 'newest'}{' '}
          {formatCount(sample.length)} of {formatCount(total)} traces.
        </p>
      ) : null}
    </section>
  );
}

function TraceVolumeChart({
  domain,
  traces,
}: {
  domain: { start: number; end: number };
  traces: Trace[];
}) {
  const buckets = bucketTraces(traces, domain, HISTOGRAM_BUCKETS);
  const tallest = Math.max(1, ...buckets.map((bucket) => bucket.total));
  const charted = buckets.reduce((sum, bucket) => sum + bucket.total, 0);
  const failed = buckets.reduce((sum, bucket) => sum + bucket.failed, 0);
  const labels = axisLabels(domain, AXIS_LABEL_COUNT);
  const height = (count: number) => `${(count / tallest) * 100}%`;

  return (
    <figure className="m-0 flex min-w-0 flex-[1_1_420px] flex-col gap-1">
      <div
        role="img"
        aria-label={`Traces over time, ${labels[0]} to ${labels[labels.length - 1]}: ${charted} traces, ${failed} failed.`}
        className="flex h-14 items-end gap-0.5"
      >
        {buckets.map((bucket) => (
          <span
            key={bucket.start}
            title={`${formatDateTime(new Date(bucket.start))}: ${bucket.total} traces, ${bucket.failed} failed`}
            className="flex h-full flex-1 flex-col justify-end gap-px"
          >
            {bucket.failed > 0 ? (
              <span className="rounded-[1px] bg-err" style={{ height: height(bucket.failed) }} />
            ) : null}
            {bucket.total > bucket.failed ? (
              <span
                className="rounded-[1px] bg-bar"
                style={{ height: height(bucket.total - bucket.failed) }}
              />
            ) : null}
          </span>
        ))}
      </div>
      <figcaption className="flex justify-between font-mono text-[11px] text-fg-3">
        {labels.map((label, index) => (
          <span key={index}>{label}</span>
        ))}
      </figcaption>
    </figure>
  );
}
