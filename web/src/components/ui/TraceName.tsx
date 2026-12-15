import { recordedTraceName, UNNAMED_TRACE_LABEL } from '../../utils/format';

/** A trace's name; a trace without a usable name shows the muted unnamed-trace label. */
export function TraceName({ name }: { name: string | null | undefined }) {
  const recorded = recordedTraceName(name);
  return recorded ? <>{recorded}</> : <span className="text-fg-3">{UNNAMED_TRACE_LABEL}</span>;
}
