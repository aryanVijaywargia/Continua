import { type ReactNode } from 'react';
import { Span, SpanWithPayload, TimelineEvent } from '../api/client';
import { DecisionValuePill } from './DecisionValuePill';
import { JsonViewer } from './JsonViewer';
import { CopyIconButton } from './trace/CopyIconButton';
import {
  formatCost,
  formatDuration,
  formatTokens,
} from '../utils/format';
import { DateTime } from './ui/DateTime';
import { SpanKindTag } from './ui/SpanKindTag';
import { StatusPill } from './ui/StatusPill';
import { StepName } from './ui/TraceName';
import type { BreadcrumbSegment } from '../utils/failureAnalysis';
import {
  formatInlineSemanticValue,
  getDecisionDetails,
} from '../utils/eventSemantics';
import type { RetrySafetyAssessment } from '../utils/retrySafety';
import { RetrySafetyDetail } from './RetrySafetyBadge';
import { SpanBreadcrumb } from './SpanBreadcrumb';
import { TruncationBanner } from './TruncationBanner';

interface SpanDetailProps {
  /** Payload fields render once the host has loaded them. */
  span: SpanWithPayload | null;
  breadcrumbPath: BreadcrumbSegment[];
  onSelectSpan: (spanId: string) => void;
  spanIndex: ReadonlyMap<string, Span>;
  events?: TimelineEvent[];
  retrySafety?: RetrySafetyAssessment | null;
  /**
   * `full` renders the whole card. `details` omits the title, metrics,
   * error, and input/output payloads, for hosts that show those elsewhere.
   */
  variant?: 'full' | 'details';
}

/**
 * A step's attributes (identifiers, parent, kind, status, times, model,
 * usage), metadata, and decisions. The `full` variant adds the title,
 * metrics, error, and payloads.
 */
export function SpanDetail({
  span,
  breadcrumbPath,
  onSelectSpan,
  spanIndex,
  events = [],
  retrySafety = null,
  variant = 'full',
}: SpanDetailProps) {
  if (!span) {
    return (
      <div className="flex h-full items-center justify-center text-fg-3">
        Select a span to view details
      </div>
    );
  }

  const isFull = variant === 'full';
  const totalTokens = (span.tokens_in ?? 0) + (span.tokens_out ?? 0);
  const parentSpan = span.parent_span_id
    ? spanIndex.get(span.parent_span_id) ?? null
    : null;
  const decisions = events.flatMap((event) => {
    if (event.span_id !== span.span_id) {
      return [];
    }

    const decision = getDecisionDetails(event);
    return decision ? [{ event, ...decision }] : [];
  });

  return (
    <div className={`flex flex-col gap-4 ${isFull ? 'h-full overflow-y-auto bg-ground p-4' : ''}`}>
      <SpanBreadcrumb path={breadcrumbPath} onSelectSpan={onSelectSpan} />

      {isFull ? (
        <div className="flex flex-col gap-2">
          <h2 className="font-mono text-sm font-medium text-fg">
            <StepName name={span.name} />
          </h2>
          <div className="flex items-center gap-2">
            <SpanKindTag boxed kind={span.kind} />
            <StatusPill status={span.status} className="text-xs" />
          </div>
          <dl className="m-0 flex flex-wrap gap-x-7 gap-y-2">
            <Metric label="Duration" value={formatDuration(span.latency_ms)} />
            <Metric label="Tokens" value={formatTokens(totalTokens)} />
            <Metric label="Cost" value={formatCost(span.cost_usd)} />
          </dl>
        </div>
      ) : null}

      {/* The Error tab of the inspector shows the message of a failed step. */}
      {span.error_message && (isFull || span.status !== 'FAILED') ? (
        <Section title={span.status === 'FAILED' ? 'Error' : 'Message'}>
          <pre
            className={`whitespace-pre-wrap break-words rounded-[3px] border px-3 py-2 font-mono text-xs leading-5 ${
              span.status === 'FAILED'
                ? 'border-err-line bg-err-bg text-err'
                : 'border-line text-fg-2'
            }`}
          >
            {span.error_message}
          </pre>
        </Section>
      ) : null}

      <Section title="Attributes">
        <dl className="m-0 grid grid-cols-[minmax(6.5rem,auto)_minmax(0,1fr)] gap-x-3 gap-y-1 font-mono text-xs">
          <DetailRow
            label="Span ID"
            value={span.span_id}
            action={
              <CopyIconButton aria-label="Copy span ID" getValue={() => span.span_id} />
            }
          />
          <DetailRow label="Span UUID" value={span.id} />
          <DetailRow label="Trace ID" value={span.trace_id} />
          {span.parent_span_id ? (
            <DetailRow
              label="Parent Span ID"
              value={
                parentSpan ? (
                  <button
                    type="button"
                    aria-label={`Select parent span ${span.parent_span_id}`}
                    className="break-all text-left text-accent hover:underline"
                    onClick={() => onSelectSpan(parentSpan.span_id)}
                  >
                    {span.parent_span_id}
                  </button>
                ) : (
                  span.parent_span_id
                )
              }
              action={
                <CopyIconButton
                  aria-label="Copy parent span ID"
                  getValue={() => span.parent_span_id ?? ''}
                />
              }
            />
          ) : null}
          <DetailRow label="Kind" value={span.kind} />
          <DetailRow label="Status" value={span.status} />
          <DetailRow label="Started" value={<DateTime value={span.started_at} />} />
          {span.ended_at ? <DetailRow label="Ended" value={<DateTime value={span.ended_at} />} /> : null}
          {span.model ? <DetailRow label="Model" value={span.model} /> : null}
          {span.provider ? <DetailRow label="Provider" value={span.provider} /> : null}
          {totalTokens > 0 ? (
            <>
              <DetailRow label="Input tokens" value={String(span.tokens_in ?? 0)} />
              <DetailRow label="Output tokens" value={String(span.tokens_out ?? 0)} />
            </>
          ) : null}
          {(span.cost_usd ?? 0) > 0 ? <DetailRow label="Cost" value={formatCost(span.cost_usd)} /> : null}
        </dl>
      </Section>

      {isFull && span.input !== undefined ? (
        <Section title="Input">
          <TruncationBanner
            title="Input payload"
            truncated={span.input_truncated}
            originalSizeBytes={span.input_original_size_bytes}
            reason={span.input_truncation_reason}
          />
          <JsonViewer data={span.input} />
        </Section>
      ) : null}

      {isFull && span.output !== undefined ? (
        <Section title="Output">
          <TruncationBanner
            title="Output payload"
            truncated={span.output_truncated}
            originalSizeBytes={span.output_original_size_bytes}
            reason={span.output_truncation_reason}
          />
          <JsonViewer data={span.output} />
        </Section>
      ) : null}

      {span.metadata && Object.keys(span.metadata).length > 0 ? (
        <Section title="Metadata">
          <JsonViewer data={span.metadata} />
        </Section>
      ) : null}

      {decisions.length > 0 ? (
        <Section title="Decisions">
          <div className="flex flex-col gap-2">
            {decisions.map((decision) => (
              <div
                key={decision.event.id}
                className="rounded-[3px] border border-line bg-panel px-3 py-2"
              >
                <div className="text-[13px] font-medium text-fg">{decision.question}</div>
                <div className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-fg-2">
                  <span>Chosen</span>
                  <DecisionValuePill tone="accent">
                    {formatInlineSemanticValue(decision.chosen)}
                  </DecisionValuePill>
                </div>
                {decision.reasoning ? (
                  <p className="mt-1.5 text-xs text-fg-2">{decision.reasoning}</p>
                ) : null}
                {decision.alternatives && decision.alternatives.length > 0 ? (
                  <div className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-fg-3">
                    <span>Alternatives</span>
                    {decision.alternatives.map((alternative, index) => (
                      <DecisionValuePill key={`${decision.event.id}-alternative-${index}`}>
                        {formatInlineSemanticValue(alternative)}
                      </DecisionValuePill>
                    ))}
                  </div>
                ) : null}
              </div>
            ))}
          </div>
        </Section>
      ) : null}

      {span.status === 'FAILED' && retrySafety ? (
        <RetrySafetyDetail assessment={retrySafety} title="Retry Safety" />
      ) : null}
    </div>
  );
}

function Section({ children, title }: { children: ReactNode; title: string }) {
  return (
    <section className="flex flex-col gap-1.5">
      <h3 className="text-[11px] uppercase tracking-[0.04em] text-fg-3">{title}</h3>
      {children}
    </section>
  );
}

function Metric({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <dt className="text-[11px] text-fg-3">{label}</dt>
      <dd className="m-0 font-mono text-[13px] text-fg">{value}</dd>
    </div>
  );
}

function DetailRow({
  action,
  label,
  value,
}: {
  action?: ReactNode;
  label: string;
  value: ReactNode;
}) {
  return (
    <div className="contents">
      <dt className="py-0.5 text-fg-3">{label}:</dt>
      <dd className="m-0 flex min-w-0 items-center gap-1 py-0.5 text-fg">
        <span className="min-w-0 [overflow-wrap:anywhere]">{value}</span>
        {action}
      </dd>
    </div>
  );
}
