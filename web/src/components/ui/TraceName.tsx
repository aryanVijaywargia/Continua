import { recordedName, UNNAMED_STEP_LABEL, UNNAMED_TRACE_LABEL } from '../../utils/format';

type NameProps = { name: string | null | undefined };

/** A recorded name; a name that is missing, empty, or only white space shows `fallback` muted. */
function RecordedName({ name, fallback }: NameProps & { fallback: string }) {
  const recorded = recordedName(name);
  return recorded ? <>{recorded}</> : <span className="text-fg-3">{fallback}</span>;
}

/** A trace's name; a trace without a usable name shows the muted unnamed-trace label. */
export function TraceName({ name }: NameProps) {
  return <RecordedName name={name} fallback={UNNAMED_TRACE_LABEL} />;
}

/** A step's name; a step without a usable name shows the muted unnamed-step label. */
export function StepName({ name }: NameProps) {
  return <RecordedName name={name} fallback={UNNAMED_STEP_LABEL} />;
}
