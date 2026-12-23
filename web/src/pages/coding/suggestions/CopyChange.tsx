import { CopyButton } from '../../../components/CopyButton';
import { MAIN_ACTION, SECOND_ACTION } from '../kit';

export function CopyChange({ change, main = true }: { change: string; main?: boolean }) {
  return (
    <CopyButton
      bare
      value={change}
      idleLabel="Copy the change"
      successLabel="Copied"
      errorLabel="Could not copy"
      className={`min-w-[120px] ${main ? MAIN_ACTION : SECOND_ACTION}`}
    />
  );
}
