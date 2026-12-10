import type { ReactNode } from 'react';
import {
  getAccessibleSummary,
  getReasonExplanation,
  getRetrySafetyLabel,
  type RetrySafetyAssessment,
  type RetrySafetyClassification,
} from '../utils/retrySafety';
import { formatInlineSemanticValue } from '../utils/eventSemantics';

interface RetrySafetyBadgeProps {
  classification: RetrySafetyClassification;
  variant: 'compact' | 'full';
  /** Tooltip, usually the reason behind the verdict. */
  title?: string;
  'aria-label'?: string;
}

const BADGE_TONES: Record<RetrySafetyClassification, string> = {
  retryable: 'border-line-strong text-ok',
  unsafe: 'border-err-line bg-err-bg text-err',
  unknown: 'border-warn-line bg-warn-bg text-warn',
};

export function RetrySafetyBadge({
  classification,
  variant,
  title,
  'aria-label': ariaLabel,
}: RetrySafetyBadgeProps) {
  return (
    <span
      className={`inline-flex shrink-0 items-center whitespace-nowrap rounded-[4px] border font-medium ${
        variant === 'compact' ? 'px-1.5 text-[11px] leading-[18px]' : 'px-2 py-0.5 text-xs'
      } ${BADGE_TONES[classification]}`}
      title={title}
      aria-label={ariaLabel}
    >
      {getRetrySafetyLabel(classification)}
    </span>
  );
}

/**
 * A retry-safety verdict with its reason and the effect fields behind it.
 * `children` adds actions under the explanation.
 */
export function RetrySafetyDetail({
  assessment,
  children,
  title,
}: {
  assessment: RetrySafetyAssessment;
  children?: ReactNode;
  title: string;
}) {
  const effectFields: Array<[string, string]> = [];
  if (assessment.effectKind !== undefined) {
    effectFields.push(['effect_kind', assessment.effectKind]);
  }
  if (assessment.hasExternalSideEffect !== undefined) {
    effectFields.push([
      'has_external_side_effect',
      formatInlineSemanticValue(assessment.hasExternalSideEffect),
    ]);
  }
  if (assessment.idempotent !== undefined) {
    effectFields.push(['idempotent', formatInlineSemanticValue(assessment.idempotent)]);
  }
  if (assessment.idempotencyKey !== undefined) {
    effectFields.push(['idempotency_key', assessment.idempotencyKey]);
  }

  return (
    <section className="flex flex-col gap-2 rounded-[3px] border border-line bg-panel px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="text-[11px] uppercase tracking-[0.04em] text-fg-3">{title}</h3>
        <RetrySafetyBadge
          classification={assessment.classification}
          variant="full"
          aria-label={getAccessibleSummary(assessment.classification)}
        />
      </div>
      <p className="text-xs leading-5 text-fg-2">{getReasonExplanation(assessment.reason)}</p>
      <p className="text-xs text-fg-3">
        Advisory only. Retry safety is inferred from recorded effect metadata.
      </p>
      {effectFields.length > 0 ? (
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 font-mono text-xs">
          {effectFields.map(([label, value]) => (
            <div key={label} className="contents">
              <dt className="text-fg-3">{label}:</dt>
              <dd className="m-0 break-words text-fg">{value}</dd>
            </div>
          ))}
        </dl>
      ) : null}
      {children}
    </section>
  );
}
