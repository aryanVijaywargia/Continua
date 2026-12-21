import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { fetchSpans, type RunDetail, type SpanList } from '../../api/client';

function costsBySpan({ spans }: SpanList): ReadonlyMap<string, number> {
  return new Map(
    spans.flatMap((span) => (span.cost_usd === undefined ? [] : [[span.span_id, span.cost_usd]]))
  );
}

const NO_COSTS: ReadonlyMap<string, number> = new Map();

/**
 * The recorded cost of the run's steps by span id, from the spans of its trace. It is undefined
 * while the spans load, and empty when they do not load.
 */
export function useStepCosts(run: RunDetail, projectId: string | undefined) {
  const query = useQuery({
    // The server writes the span of a step with the step, so new steps are new costs.
    queryKey: ['run-step-costs', run.trace_id, run.steps.length, run.ended_at ?? null],
    queryFn: () => fetchSpans(run.trace_id, projectId),
    placeholderData: keepPreviousData,
    select: costsBySpan,
  });
  return query.data ?? (query.error ? NO_COSTS : undefined);
}
