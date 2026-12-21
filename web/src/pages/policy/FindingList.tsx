import { AlertTriangle, OctagonX } from 'lucide-react';
import type { Finding } from './findings';

const MAX_SHOWN = 50;

const TONES = {
  error: { icon: OctagonX, label: 'Error', text: 'text-err' },
  warning: { icon: AlertTriangle, label: 'Warning', text: 'text-warn' },
} as const;

/** Findings with the rule and the line of each. A line that the user changed has no button. */
export function FindingList({
  findings,
  firstMessageId,
  onShowLine,
}: {
  /** line is the one in the editor now, or undefined after a change of it. */
  findings: Array<Omit<Finding, 'line'> & { line: number | undefined }>;
  firstMessageId?: string;
  onShowLine: (line: number) => void;
}) {
  return (
    <>
      <ul className="m-0 grid list-none gap-2.5 p-0">
        {findings.slice(0, MAX_SHOWN).map(({ line, message, place, tone, tools }, index) => {
          const { icon: Icon, label, text } = TONES[tone];
          return (
            <li key={index} className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-2 text-xs leading-5">
              <Icon aria-hidden="true" className={`mt-[3px] h-3.5 w-3.5 ${text}`} strokeWidth={1.75} />
              <div className="min-w-0">
                <div className="flex flex-wrap items-baseline gap-x-2">
                  <span className={`font-medium ${text}`}>{label}</span>
                  {tools ? (
                    <span className="min-w-0 font-mono font-medium text-fg [overflow-wrap:anywhere]">
                      {tools}
                    </span>
                  ) : null}
                  {line === undefined ? (
                    <span className="text-fg-3">line changed</span>
                  ) : (
                    <button
                      type="button"
                      className="text-accent hover:underline"
                      onClick={() => onShowLine(line)}
                    >
                      Line {line}
                    </button>
                  )}
                </div>
                <p id={index === 0 ? firstMessageId : undefined} className="m-0 text-fg [overflow-wrap:anywhere]">
                  {message}
                </p>
                {place ? (
                  <p className="m-0 font-mono text-[11px] text-fg-3 [overflow-wrap:anywhere]">{place}</p>
                ) : null}
              </div>
            </li>
          );
        })}
      </ul>
      {findings.length > MAX_SHOWN ? (
        <p className="m-0 mt-2 text-xs text-fg-2">And {findings.length - MAX_SHOWN} more.</p>
      ) : null}
    </>
  );
}
