import { StepName } from '../../components/ui/TraceName';
import { stepLabel } from '../../utils/format';

/**
 * The step name of an event, as a link to the step. Only the name is a
 * control, so the rest of the row stays text to select and copy.
 *
 * Below lg the row has two lines, and the name alone is too short to tap.
 * The padding makes it 8px taller and the negative margin keeps the layout:
 * 6px go up into the row padding and 2px down into the gap above the message,
 * so the target does not cover the message.
 */
export function OpenStepButton({
  name,
  onOpen,
}: {
  name: string | null | undefined;
  onOpen: () => void;
}) {
  const label = `Open step ${stepLabel(name)}`;
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={onOpen}
      className="max-w-full justify-self-start truncate text-left font-mono text-accent hover:underline max-lg:-mb-0.5 max-lg:-mt-1.5 max-lg:pb-0.5 max-lg:pt-1.5"
    >
      <StepName name={name} />
    </button>
  );
}
