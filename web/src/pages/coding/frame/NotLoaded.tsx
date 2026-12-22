import { QUIET_ACTION } from '../kit';

/** An error that fits in the side menu. */
export function NotLoaded({
  onRetry,
  retrying,
  what,
}: {
  onRetry: () => void;
  retrying: boolean;
  what: string;
}) {
  return (
    <div role="alert" className="px-2 py-1 text-xs text-fg-2">
      Could not load the {what}.
      <button
        type="button"
        aria-disabled={retrying}
        onClick={retrying ? undefined : onRetry}
        className={`-ml-2 ${QUIET_ACTION}`}
      >
        Try again
      </button>
    </div>
  );
}
