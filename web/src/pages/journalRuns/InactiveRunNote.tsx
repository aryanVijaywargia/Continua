import type { RunDetail } from '../../api/client';
import { DateTime } from '../../components/ui/DateTime';
import { lastActivityMs } from './journalRunsView';

/** Says why an open run is not running: its agent is gone, and nobody said that the run ended. */
export function InactiveRunNote({ className = '', run }: { className?: string; run: RunDetail }) {
  return (
    <p className={`m-0 text-xs text-fg-2 ${className}`}>
      No {run.origin === 'sdk' ? 'program' : 'agent'} is connected to this run. The last activity was{' '}
      <DateTime value={new Date(lastActivityMs(run)).toISOString()} />. The run is still open, so a call
      that belongs to it can go on with it.
    </p>
  );
}
