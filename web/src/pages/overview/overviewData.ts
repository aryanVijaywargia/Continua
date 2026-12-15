import type { Span, Trace } from '../../api/client';
import { findPrimaryFailedSpan } from '../../utils/failureAnalysis';
import { formatDuration, recordedTraceName } from '../../utils/format';

export type OverviewRange = '24h' | '7d' | '30d' | 'all';

const DAY_MS = 24 * 60 * 60 * 1000;

export const OVERVIEW_RANGES: ReadonlyArray<{
  value: OverviewRange;
  label: string;
  /** The period before the range, as read after "against". */
  prior?: string;
  ms?: number;
}> = [
  { value: '24h', label: 'Last 24 hours', prior: 'the prior 24 hours', ms: DAY_MS },
  { value: '7d', label: 'Last 7 days', prior: 'the prior 7 days', ms: 7 * DAY_MS },
  { value: '30d', label: 'Last 30 days', prior: 'the prior 30 days', ms: 30 * DAY_MS },
  { value: 'all', label: 'All time' },
];

export function parseOverviewRange(value: string | null): OverviewRange {
  return OVERVIEW_RANGES.some((option) => option.value === value)
    ? (value as OverviewRange)
    : 'all';
}

export interface OverviewWindow {
  /** ISO start of the range; undefined for "all time". */
  from?: string;
  /** The equal period just before the range, for comparisons. */
  prior?: { from: string; to: string; label: string };
}

export function overviewWindow(range: OverviewRange, now: number): OverviewWindow {
  const option = OVERVIEW_RANGES.find((item) => item.value === range);
  if (!option?.ms || !option.prior) {
    return {};
  }
  return {
    from: new Date(now - option.ms).toISOString(),
    prior: {
      from: new Date(now - 2 * option.ms).toISOString(),
      // The trace list bounds are inclusive; stop 1ms short of the range start.
      to: new Date(now - option.ms - 1).toISOString(),
      label: option.prior,
    },
  };
}

/** Builds a traces-list link that carries the exact overview range start. */
export function buildTracesLink(
  rangeStart: string | undefined,
  extra: Record<string, string> = {}
): string {
  const params = new URLSearchParams(extra);
  if (rangeStart) {
    params.set('start_time_from', rangeStart);
  }
  const query = params.toString();
  return query ? `/traces?${query}` : '/traces';
}

/**
 * A share as a percentage: one decimal under 10% ("1.7%"), whole numbers
 * above ("96%"). Tiny and near-total shares do not round to 0% or 100%.
 */
export function formatShare(part: number, whole: number): string {
  if (whole <= 0) {
    return '—';
  }
  const pct = (part / whole) * 100;
  if (part > 0 && pct < 0.1) {
    return '<0.1%';
  }
  if (part < whole && pct > 99.5) {
    return '>99%';
  }
  return `${pct < 10 ? Number(pct.toFixed(1)) : Math.round(pct)}%`;
}

/**
 * Names the traces a figure was derived from: "all 12 traces in range", or
 * "the 100 most recent of 2,184 traces in range" when only a sample loaded.
 */
export function describeSample(
  loaded: number,
  total: number,
  suffix = 'in range'
): string {
  const traces = `${total.toLocaleString('en-US')} ${total === 1 ? 'trace' : 'traces'}`;
  if (loaded < total) {
    return `the ${loaded} most recent of ${traces} ${suffix}`;
  }
  return total === 1 ? `the one trace ${suffix}` : `all ${traces} ${suffix}`;
}

function signed(value: number, text: string): string {
  return `${value > 0 ? '+' : '−'}${text}`;
}

/** "+6% against the prior 24 hours", from two recorded trace counts. */
export function describeCountChange(current: number, prior: number, priorLabel: string): string {
  if (prior === 0) {
    return current === 0 ? `None in ${priorLabel} either` : `None in ${priorLabel}`;
  }
  const pct = Math.round(((current - prior) / prior) * 100);
  return pct === 0
    ? `No change against ${priorLabel}`
    : `${signed(pct, `${Math.abs(pct)}%`)} against ${priorLabel}`;
}

/** Failure-rate change in percentage points; null when a period has no traces. */
export function describeRateChange(
  current: { failed: number; total: number },
  prior: { failed: number; total: number },
  priorLabel: string
): string | null {
  if (current.total === 0 || prior.total === 0) {
    return null;
  }
  const points =
    Math.round(((current.failed / current.total - prior.failed / prior.total) * 100) * 10) / 10;
  return points === 0
    ? `No change against ${priorLabel}`
    : `${signed(points, `${Math.abs(points)} pts`)} against ${priorLabel}`;
}

/** "+1.94s against the prior 24 hours", from two p95 durations. */
export function describeDurationChange(
  current: number,
  prior: number,
  priorLabel: string
): string {
  const delta = current - prior;
  return delta === 0
    ? `No change against ${priorLabel}`
    : `${signed(delta, formatDuration(Math.abs(delta)))} against ${priorLabel}`;
}

function recordedDuration(trace: Trace): number | null {
  if (!trace.ended_at) {
    return null;
  }
  const ms = Date.parse(trace.ended_at) - Date.parse(trace.started_at);
  return Number.isFinite(ms) && ms >= 0 ? ms : null;
}

/** Nearest-rank percentile of values sorted ascending. */
function percentile(sorted: number[], p: number): number {
  return sorted[Math.max(Math.ceil((p / 100) * sorted.length) - 1, 0)];
}

export interface DurationStats {
  /** Traces that recorded both a start and an end time. */
  count: number;
  p50: number;
  p95: number;
}

/** p50 and p95 of the recorded trace durations; null when no trace has ended. */
export function durationStats(traces: Trace[]): DurationStats | null {
  const durations = traces
    .map(recordedDuration)
    .filter((ms): ms is number => ms !== null)
    .sort((left, right) => left - right);
  if (durations.length === 0) {
    return null;
  }
  return {
    count: durations.length,
    p50: percentile(durations, 50),
    p95: percentile(durations, 95),
  };
}

export interface NameDurations extends DurationStats {
  /** The trace name without outer white space; '' for traces without a name. */
  name: string;
}

/** Duration percentiles for each trace name, slowest p95 first. */
export function durationsByName(traces: Trace[]): NameDurations[] {
  const byName = new Map<string, Trace[]>();
  for (const trace of traces) {
    const name = recordedTraceName(trace.name) ?? '';
    const group = byName.get(name);
    if (group) {
      group.push(trace);
    } else {
      byName.set(name, [trace]);
    }
  }
  return [...byName].flatMap(([name, group]) => {
    const stats = durationStats(group);
    return stats ? [{ name, ...stats }] : [];
  }).sort((left, right) => right.p95 - left.p95);
}

export interface UsageSummary {
  /** Null when no trace recorded a cost, so it is not shown as $0. */
  costUsd: number | null;
  costPerTrace: number | null;
  tokens: number;
}

export function summarizeUsage(traces: Trace[]): UsageSummary {
  const costed = traces.filter((trace) => (trace.total_cost_usd ?? 0) > 0);
  const costUsd = costed.reduce((sum, trace) => sum + (trace.total_cost_usd ?? 0), 0);
  return {
    costUsd: costed.length > 0 ? costUsd : null,
    costPerTrace: costed.length > 0 ? costUsd / traces.length : null,
    tokens: traces.reduce(
      (sum, trace) => sum + (trace.total_tokens_in ?? 0) + (trace.total_tokens_out ?? 0),
      0
    ),
  };
}

export interface FailureGroup {
  key: string;
  /** The failing step's kind; undefined when the trace recorded no failed step. */
  kind?: Span['kind'];
  /**
   * The failing step's name. When no step failed: the trace name without
   * outer white space, or '' for a trace without a name.
   */
  step: string;
  /** Error message of the most recent failure in the group. */
  error: string | null;
  traceCount: number;
  lastSeen: string;
}

/**
 * Groups traces with failures by the step that failed first in each trace.
 * A trace with no failed step groups under its own name, so it still counts.
 */
export function groupFailures(samples: Array<{ trace: Trace; spans: Span[] }>): FailureGroup[] {
  const groups = new Map<string, FailureGroup>();
  for (const { spans, trace } of samples) {
    const span = findPrimaryFailedSpan(spans);
    const traceName = recordedTraceName(trace.name) ?? '';
    const key = span ? `${span.kind}:${span.name}` : `trace:${traceName}`;
    const seenAt = span
      ? (span.ended_at ?? span.started_at)
      : (trace.ended_at ?? trace.started_at);
    const error = span?.error_message?.trim() || null;
    const group = groups.get(key);
    if (!group) {
      groups.set(key, {
        key,
        kind: span?.kind,
        step: span?.name ?? traceName,
        error,
        traceCount: 1,
        lastSeen: seenAt,
      });
      continue;
    }
    group.traceCount += 1;
    if (Date.parse(seenAt) > Date.parse(group.lastSeen)) {
      group.lastSeen = seenAt;
      group.error = error ?? group.error;
    }
  }
  return [...groups.values()].sort(
    (left, right) =>
      right.traceCount - left.traceCount || Date.parse(right.lastSeen) - Date.parse(left.lastSeen)
  );
}

export interface ModelCost {
  /** Null for steps that recorded a cost but no model. */
  model: string | null;
  costUsd: number;
}

/** Recorded step cost summed by model, most expensive first. */
export function costByModel(spans: Span[]): ModelCost[] {
  const byModel = new Map<string | null, number>();
  for (const span of spans) {
    if ((span.cost_usd ?? 0) <= 0) {
      continue;
    }
    const model = span.model?.trim() || null;
    byModel.set(model, (byModel.get(model) ?? 0) + (span.cost_usd ?? 0));
  }
  return [...byModel]
    .map(([model, costUsd]) => ({ model, costUsd }))
    .sort((left, right) => right.costUsd - left.costUsd);
}

export interface StepCoverage {
  steps: number;
  llmSteps: number;
  llmWithTokens: number;
  llmWithCost: number;
  truncated: number;
}

export function stepCoverage(spans: Span[]): StepCoverage {
  const llm = spans.filter((span) => span.kind === 'LLM');
  return {
    steps: spans.length,
    llmSteps: llm.length,
    llmWithTokens: llm.filter((span) => span.tokens_in != null || span.tokens_out != null)
      .length,
    llmWithCost: llm.filter((span) => span.cost_usd != null).length,
    truncated: spans.filter((span) => span.input_truncated || span.output_truncated).length,
  };
}
