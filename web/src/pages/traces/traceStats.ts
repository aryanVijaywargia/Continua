import type { Trace } from '../../api/client';
import { getTraceTiming } from '../../utils/format';

/** The largest page the traces API returns; the KPI strip reads one such page. */
export const TRACE_SAMPLE_LIMIT = 200;

const MIN_HISTOGRAM_SPAN_MS = 60_000;

/** Nearest-rank percentile; null for no values. */
export function percentile(values: number[], p: number): number | null {
  if (values.length === 0) {
    return null;
  }
  const sorted = [...values].sort((left, right) => left - right);
  return sorted[Math.max(0, Math.ceil((p / 100) * sorted.length) - 1)];
}

export interface TraceSampleStats {
  /** p95 of recorded durations; running and unfinished traces are left out. */
  p95DurationMs: number | null;
  /** Sum of recorded trace costs; null when no trace records a cost. */
  costUsd: number | null;
}

export function summarizeTraces(traces: Trace[]): TraceSampleStats {
  const durations = traces.flatMap((trace) => {
    const timing = getTraceTiming(trace);
    return !timing.running && timing.durationMs != null ? [timing.durationMs] : [];
  });
  const costs = traces.flatMap((trace) =>
    trace.total_cost_usd == null ? [] : [trace.total_cost_usd]
  );
  return {
    p95DurationMs: percentile(durations, 95),
    costUsd: costs.length > 0 ? costs.reduce((sum, cost) => sum + cost, 0) : null,
  };
}

/**
 * The time span the traces-over-time chart covers: the filter window when one
 * is set, otherwise from the earliest sampled trace to now.
 */
export function histogramDomain(
  traces: Trace[],
  { fromMs, toMs, now }: { fromMs?: number; toMs?: number; now: number }
): { start: number; end: number } | null {
  const startedAt = traces
    .map((trace) => Date.parse(trace.started_at))
    .filter((value) => Number.isFinite(value));
  if (startedAt.length === 0) {
    return null;
  }
  const end = toMs ?? Math.max(now, ...startedAt);
  const start = Math.min(fromMs ?? Math.min(...startedAt), end - MIN_HISTOGRAM_SPAN_MS);
  return { start, end };
}

export interface TraceBucket {
  start: number;
  end: number;
  total: number;
  failed: number;
}

export function bucketTraces(
  traces: Trace[],
  { start, end }: { start: number; end: number },
  count: number
): TraceBucket[] {
  const width = (end - start) / count;
  const buckets = Array.from({ length: count }, (_, index) => ({
    start: start + index * width,
    end: start + (index + 1) * width,
    total: 0,
    failed: 0,
  }));
  for (const trace of traces) {
    const startedAt = Date.parse(trace.started_at);
    if (!(startedAt >= start && startedAt <= end)) {
      continue;
    }
    const bucket = buckets[Math.min(count - 1, Math.floor((startedAt - start) / width))];
    bucket.total += 1;
    if (trace.status === 'FAILED') {
      bucket.failed += 1;
    }
  }
  return buckets;
}

const DAY_MS = 24 * 60 * 60 * 1000;

/**
 * Evenly spaced axis labels. Labels less than a day apart read as clock times
 * with the weekday where the day changes ("Thu 14:00", "20:00", "Fri 02:00");
 * labels a day or more apart read as calendar days ("Dec 8").
 */
export function axisLabels(
  { start, end }: { start: number; end: number },
  count: number
): string[] {
  const step = (end - start) / (count - 1);
  let previousDay = '';
  return Array.from({ length: count }, (_, index) => {
    const date = new Date(start + index * step);
    if (step >= DAY_MS) {
      return date.toLocaleDateString('en-US', { month: 'short', day: 'numeric' });
    }
    const time = date.toLocaleTimeString('en-US', {
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    });
    const day = date.toLocaleDateString('en-US', { weekday: 'short' });
    const label = day === previousDay ? time : `${day} ${time}`;
    previousDay = day;
    return label;
  });
}
