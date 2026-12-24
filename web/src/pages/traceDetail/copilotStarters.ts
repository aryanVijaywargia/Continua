import type { TimelineTraceStatus } from '../../api/client';

/** The questions that the copilot offers for a trace in this state. */
export function copilotStarters(status: TimelineTraceStatus): string[] {
  return [
    ...(status === 'FAILED' ? ['Why did this fail?'] : []),
    'Where did the time go?',
  ];
}
