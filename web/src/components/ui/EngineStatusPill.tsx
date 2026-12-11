import type { EngineStatus, EngineStatusTone } from './engineStatus';

const DOT_CLASS: Record<EngineStatusTone, string> = {
  ok: 'bg-ok',
  warn: 'bg-warn',
  err: 'bg-err',
  off: 'bg-line-strong',
};

/** Dot, label, and lag: "● Engine healthy  lag 0". */
export function EngineStatusPill({ status }: { status: EngineStatus }) {
  return (
    <span data-tone={status.tone} className="flex min-w-0 flex-1 items-center gap-[9px]">
      <span aria-hidden="true" className={`mx-1 h-2 w-2 shrink-0 rounded-full ${DOT_CLASS[status.tone]}`} />
      <span className="min-w-0 flex-1 truncate">{status.label}</span>
      {status.detail ? (
        <span className="font-mono text-[11px] text-fg-3">{status.detail}</span>
      ) : null}
    </span>
  );
}
