import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { fetchSpans, type RunDetail, type SpanList } from '../../api/client';

function costsBySpan({ spans }: SpanList): ReadonlyMap<string, number> {
  return new Map(
    spans.flatMap((span) => (span.cost_usd === undefined ? [] : [[span.span_id, span.cost_usd]]))
  );
}

const NO_COSTS: ReadonlyMap<string, number> = new Map();

/** The recorded costs of the steps of a run by span id, and whether more of them can come. */
export interface StepCosts {
  bySpan: ReadonlyMap<string, number>;
  /** The spans load. bySpan can have the costs of the steps before. */
  loading: boolean;
}

/** The recorded cost of the run's steps, from the spans of its trace. */
export function useStepCosts(run: RunDetail, projectId: string | undefined): StepCosts {
  const query = useQuery({
    // The server writes the span of a step with the step, so new steps are new costs.
    queryKey: ['run-step-costs', run.trace_id, run.steps.length, run.ended_at ?? null],
    queryFn: () => fetchSpans(run.trace_id, projectId),
    placeholderData: keepPreviousData,
    select: costsBySpan,
  });
  return {
    bySpan: query.data ?? NO_COSTS,
    loading: query.isPending || query.isPlaceholderData,
  };
}
