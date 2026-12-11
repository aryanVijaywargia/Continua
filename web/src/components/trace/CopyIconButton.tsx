import { Check, Copy } from 'lucide-react';
import { CopyButton } from '../CopyButton';

/** A borderless copy icon; `aria-label` names what it copies. */
export function CopyIconButton({
  'aria-label': ariaLabel,
  getValue,
}: {
  'aria-label': string;
  getValue: () => string;
}) {
  return (
    <CopyButton
      aria-label={ariaLabel}
      getValue={getValue}
      idleLabel={<Copy aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.5} />}
      successLabel={<Check aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.5} />}
      className="h-5 w-5 shrink-0 border-0 bg-transparent px-0 py-0 text-fg-3 shadow-none hover:text-fg"
    />
  );
}
