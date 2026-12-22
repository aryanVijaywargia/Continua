import { CopyButton } from '../../../components/CopyButton';
import { MAIN_ACTION } from '../kit';

export function CopyChange({ change }: { change: string }) {
  return (
    <CopyButton
      bare
      value={change}
      idleLabel="Copy the change"
      successLabel="Copied"
      errorLabel="Could not copy"
      className={`min-w-[150px] ${MAIN_ACTION}`}
    />
  );
}
