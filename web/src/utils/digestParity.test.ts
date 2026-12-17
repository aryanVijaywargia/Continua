import { describe, expect, it } from 'vitest';
import type { Span, TimelineEvent, TimelineTraceStatus } from '../api/client';
import { computeRetrySafetyAnalysis } from '../pages/useRetrySafetyAnalysis';
import { buildFailureAnalysis, evaluateStaleTraceSignal } from './failureAnalysis';
import { classifyRunningTrace, computeOpenWaits } from './waitStallAnalysis';

// internal/digest ports these analyses to Go, and its TestParity runs the same
// fixtures. A fixture's "expected" is the findings of both, with snake_case keys
// and without null fields.
interface ParityFixture {
  input: {
    trace_status: TimelineTraceStatus;
    trace_started_at?: string;
    engine_wait_kind?: string;
    now: string;
    spans: Span[];
    events: TimelineEvent[];
  };
  expected: unknown;
}

const fixtures = import.meta.glob<ParityFixture>(
  '../../../internal/digest/testdata/parity/*.json',
  { eager: true, import: 'default' }
);

describe('digest parity with internal/digest', () => {
  it.each(Object.entries(fixtures))('%s', (_path, fixture) => {
    expect(findings(fixture.input)).toEqual(fixture.expected);
  });

  it('loads the shared fixtures', () => {
    expect(Object.keys(fixtures).length).toBeGreaterThan(0);
  });
});

function findings(input: ParityFixture['input']): unknown {
  const { spans, events } = input;
  const now = new Date(input.now);
  const { summary, inlineErrorPreviews } = buildFailureAnalysis(spans, events);
  const retrySafety = computeRetrySafetyAnalysis(spans, events);
  const waitStall = classifyRunningTrace({
    traceStatus: input.trace_status,
    traceStartedAt: input.trace_started_at,
    spans,
    events,
    engineWait: input.engine_wait_kind ? { kind: input.engine_wait_kind } : null,
    now,
  });

  return withoutNulls({
    failure: {
      ...snakeKeys(summary),
      primary_failed_span: undefined,
      primary_failed_span_id: summary.primaryFailedSpan?.span_id,
      breadcrumb_path: summary.breadcrumbPath.map(snakeKeys),
      inline_error_previews: Object.fromEntries(inlineErrorPreviews),
    },
    stale: snakeKeys(
      evaluateStaleTraceSignal({
        traceStatus: input.trace_status,
        traceStartedAt: input.trace_started_at,
        spans,
        events,
        now,
      })
    ),
    retry_safety: {
      spans: Object.fromEntries(
        [...retrySafety.spanAssessments].map(([spanId, assessment]) => [
          spanId,
          snakeKeys(assessment),
        ])
      ),
      trace: snakeKeys(retrySafety.traceAssessment),
    },
    wait_stall: waitStall && snakeKeys(waitStall),
    open_waits: computeOpenWaits(events).map((openWait) => openWait.event.id),
  });
}

function snakeKeys(value: object): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(value).map(([key, field]) => [
      key.replace(/[A-Z]/g, (letter) => `_${letter.toLowerCase()}`),
      field,
    ])
  );
}

function withoutNulls(value: object): unknown {
  return JSON.parse(JSON.stringify(value, (_key, field) => field ?? undefined));
}
