import { Check, Minus, X } from 'lucide-react';

type PillTone = 'ok' | 'failed' | 'running' | 'waiting' | 'stopped';

const STATUS_PILLS: Record<string, { label: string; tone: PillTone }> = {
  OK: { label: 'OK', tone: 'ok' },
  COMPLETED: { label: 'Completed', tone: 'ok' },
  CONTINUED_AS_NEW: { label: 'Continued as new', tone: 'ok' },
  FAILED: { label: 'Failed', tone: 'failed' },
  RUNNING: { label: 'Running', tone: 'running' },
  STARTED: { label: 'Running', tone: 'running' },
  WAITING: { label: 'Waiting', tone: 'waiting' },
  QUEUED: { label: 'Queued', tone: 'waiting' },
  SCHEDULED: { label: 'Scheduled', tone: 'waiting' },
  SUSPENDED: { label: 'Suspended', tone: 'waiting' },
  QUARANTINED: { label: 'Quarantined', tone: 'waiting' },
  CANCELLED: { label: 'Cancelled', tone: 'stopped' },
  TERMINATED: { label: 'Terminated', tone: 'stopped' },
  // A step with a live status and no end in a trace that is no longer running.
  NOT_CLOSED: { label: 'Not closed', tone: 'stopped' },
  // The other states of an engine v2 run and its steps.
  ARMED: { label: 'Armed', tone: 'waiting' },
  OPEN: { label: 'Running', tone: 'running' },
  WAITING_GATE: { label: 'Waiting', tone: 'waiting' },
  // No agent is connected to the open run.
  INACTIVE: { label: 'Inactive', tone: 'stopped' },
  AWAITING_GATE: { label: 'Waiting for approval', tone: 'waiting' },
  IN_DOUBT: { label: 'In doubt', tone: 'waiting' },
  REPLAYED: { label: 'Replayed', tone: 'ok' },
  PENDING: { label: 'Pending', tone: 'waiting' },
  ABANDONED: { label: 'Abandoned', tone: 'stopped' },
  SUPERSEDED: { label: 'Superseded', tone: 'stopped' },
  // The states of an item of an undo.
  PLANNED: { label: 'Planned', tone: 'waiting' },
  DONE: { label: 'Done', tone: 'ok' },
  MANUAL: { label: 'By hand', tone: 'waiting' },
  CANNOT_UNDO: { label: 'Cannot be undone', tone: 'stopped' },
  SKIPPED: { label: 'Skipped', tone: 'stopped' },
  // The states of an engine v2 gate.
  APPROVED: { label: 'Approved', tone: 'ok' },
  REJECTED: { label: 'Rejected', tone: 'failed' },
  EXPIRED: { label: 'Expired', tone: 'stopped' },
  CONSUMED: { label: 'Used', tone: 'ok' },
};

const TONE_TEXT: Record<PillTone, string> = {
  ok: 'text-fg-3',
  failed: 'font-medium text-err',
  running: 'font-medium text-accent',
  waiting: 'font-medium text-warn',
  stopped: 'text-fg-3',
};

function ToneIcon({ tone }: { tone: PillTone }) {
  switch (tone) {
    case 'ok':
      return <Check aria-hidden="true" className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />;
    case 'failed':
      return <X aria-hidden="true" className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />;
    case 'running':
      return <span aria-hidden="true" className="mx-[3px] h-[7px] w-[7px] shrink-0 rounded-full bg-accent" />;
    case 'waiting':
      return (
        <span aria-hidden="true" className="mx-[3px] h-[7px] w-[7px] shrink-0 rounded-full border-2 border-warn" />
      );
    case 'stopped':
      return <Minus aria-hidden="true" className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />;
  }
}

/**
 * Run, trace, and step status: OK, Completed, Failed, Running, Waiting,
 * Cancelled, and the other engine states. `status` is case-insensitive;
 * `label` overrides the text (e.g. a COMPLETED trace shown as "OK").
 * Text size follows the parent; `boxed` draws the bordered 12px variant
 * used next to page titles.
 */
export function StatusPill({
  boxed = false,
  className = '',
  label,
  status,
}: {
  boxed?: boolean;
  className?: string;
  label?: string;
  status: string;
}) {
  const key = status.toUpperCase();
  const pill = STATUS_PILLS[key] ?? { label: status, tone: 'stopped' as const };
  const box = boxed
    ? `rounded-[3px] border px-2 py-0.5 text-xs ${
        pill.tone === 'failed' ? 'border-err-line bg-err-bg' : 'border-line-strong'
      }`
    : '';

  return (
    <span
      data-status={key}
      className={`inline-flex items-center gap-1.5 whitespace-nowrap ${TONE_TEXT[pill.tone]} ${box} ${className}`}
    >
      <ToneIcon tone={pill.tone} />
      {label ?? pill.label}
    </span>
  );
}
