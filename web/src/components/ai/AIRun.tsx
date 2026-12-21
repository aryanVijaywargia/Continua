import { Check, LoaderCircle, X } from 'lucide-react';
import { memo, useMemo } from 'react';
import type { AIRunEvent } from '../../api/client';
import { formatDuration } from '../../utils/format';
import { Btn } from '../DebuggerKit';
import { AIAnswer } from './AIAnswer';
import { describeRun, type AIToolCall } from './aiRunView';
import { splitScope } from './aiScope';
import { ManageUsageLink } from './PlanUsage';
import type { OpenRecord } from './EvidenceChip';

/**
 * One question with the work of the run, its answer, and how it ended. It
 * renders again only for its own events, not for those of a later run.
 */
export const AIRun = memo(function AIRun({
  events,
  onAskAgain,
  openRecord,
}: {
  events: AIRunEvent[];
  /** Set on the last run of a chat, when it did not give a complete answer. */
  onAskAgain?: () => void;
  openRecord?: OpenRecord;
}) {
  const view = useMemo(() => describeRun(events), [events]);
  return (
    <article className="flex min-w-0 flex-col gap-2.5" aria-label={view.question}>
      <AIQuestion text={view.question} />
      {view.plan ? (
        <section className="rounded-[3px] border border-line bg-panel px-3 py-2">
          <h3 className="m-0 mb-1.5 text-[11px] uppercase tracking-[0.06em] text-fg-3">Plan</h3>
          <AIAnswer evidence={view.evidence} openRecord={openRecord} text={view.plan} />
        </section>
      ) : null}
      {view.parts.map((part) =>
        part.kind === 'tools' ? (
          <ul key={part.seq} aria-label="Reads" className="m-0 flex list-none flex-col p-0">
            {part.calls.map((call) => (
              <ToolRow key={call.seq} call={call} stopped={!view.running} />
            ))}
          </ul>
        ) : (
          <AIAnswer
            key={part.seq}
            evidence={view.evidence}
            openRecord={openRecord}
            text={part.text}
          />
        )
      )}
      {view.running ? <Working /> : null}
      {view.end ? (
        <div
          className={`flex flex-wrap items-center gap-2 rounded-[3px] border px-3 py-2 text-xs ${
            view.end.tone === 'err'
              ? 'border-err-line bg-err-bg text-err'
              : 'border-warn-line bg-warn-bg text-warn'
          }`}
        >
          <span className="min-w-0 flex-1 basis-40 [overflow-wrap:anywhere]">{view.end.text}</span>
          {view.end.planLimit ? (
            <ManageUsageLink className="h-7 rounded-md bg-fg px-2.5 text-ground hover:opacity-90" />
          ) : null}
          {onAskAgain ? (
            <Btn kind="secondary" size="sm" type="button" onClick={onAskAgain}>
              Ask again
            </Btn>
          ) : null}
        </div>
      ) : null}
      {view.running ? null : (
        <p className="m-0 text-[11px] text-fg-3">
          {view.mode === 'pro' ? 'Pro' : 'Fast'} · <span className="font-mono">{view.model}</span> ·{' '}
          {view.tokens.toLocaleString('en-US')} tokens
        </p>
      )}
    </article>
  );
});

export function AIQuestion({ text }: { text: string }) {
  const { question, scope } = splitScope(text);
  return (
    <div className="flex flex-col gap-1.5 rounded-[3px] border border-line bg-code px-3 py-2 [overflow-wrap:anywhere]">
      <p className="m-0 whitespace-pre-wrap text-[13px] font-semibold text-fg">{question}</p>
      {scope ? <p className="m-0 text-[11px] text-fg-3">{scope}</p> : null}
    </div>
  );
}

export function Working() {
  return (
    <p className="m-0 flex items-center gap-1.5 text-xs text-fg-2">
      <LoaderCircle aria-hidden="true" className="h-3.5 w-3.5 motion-safe:animate-spin" />
      Working…
    </p>
  );
}

/** Whether a tool call runs, ended, failed, or never ended because its run did. */
export function ToolCallIcon({ call, stopped }: { call: AIToolCall; stopped: boolean }) {
  const iconClass = 'h-3 w-3 shrink-0';
  if (call.failed) {
    return <X aria-label="Failed" className={`${iconClass} text-err`} />;
  }
  if (call.done) {
    return <Check aria-label="Done" className={`${iconClass} text-ok`} />;
  }
  return stopped ? (
    <X aria-label="Stopped" className={`${iconClass} text-fg-3`} />
  ) : (
    <LoaderCircle aria-label="In progress" className={`${iconClass} motion-safe:animate-spin`} />
  );
}

function ToolRow({ call, stopped }: { call: AIToolCall; stopped: boolean }) {
  return (
    <li className="flex min-w-0 items-center gap-2 border-b border-line py-1 text-xs text-fg-2">
      <ToolCallIcon call={call} stopped={stopped} />
      <span className="shrink-0 font-mono text-[11px] text-fg">{call.tool}</span>
      <bdi className={`min-w-0 flex-1 truncate ${call.failed ? 'text-err' : ''}`} title={call.summary}>
        {call.summary}
      </bdi>
      {call.durationMs === undefined ? null : (
        <span className="shrink-0 font-mono text-[11px] text-fg-3">
          {formatDuration(call.durationMs)}
        </span>
      )}
    </li>
  );
}
