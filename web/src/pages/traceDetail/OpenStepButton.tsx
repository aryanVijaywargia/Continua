import { StepName } from '../../components/ui/TraceName';
import { stepLabel } from '../../utils/format';

/**
 * The step name of an event, as a link to the step on the Execution tab. Only
 * the name is a control, so the rest of the row stays text to select and copy.
 */
export function OpenStepButton({
  name,
  onOpen,
}: {
  name: string | null | undefined;
  onOpen: () => void;
}) {
  const label = `Open step ${stepLabel(name)} in Execution`;
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={onOpen}
      className="max-w-full justify-self-start truncate text-left font-mono text-accent hover:underline"
    >
      <StepName name={name} />
    </button>
  );
}
