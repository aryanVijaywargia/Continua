import type { EngineRunStatus, TimelineTraceStatus } from '../../api/client';

/** The questions that the copilot offers for a trace in this state. */
export function copilotStarters(
  status: TimelineTraceStatus,
  engineStatus?: EngineRunStatus
): string[] {
  return [
    ...(status === 'FAILED' ? ['Why did this fail?'] : []),
    ...(engineStatus === 'WAITING' ? ['Why is this run waiting?'] : []),
    'Where did the time go?',
  ];
}
