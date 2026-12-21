import { forwardRef, useMemo } from 'react';
import { plural } from '../engineRuns/engineRunsView';
import type { ShownFinding } from './findings';
import { LINE_HEIGHT } from './showLine';

const PADDING = 8;
const MIN_LINES = 16;

/** The text of the policy with the numbers of its lines. A line with a finding has a mark. */
export const PolicyEditor = forwardRef<
  HTMLTextAreaElement,
  {
    describedBy: string;
    findings: ShownFinding[];
    id: string;
    invalid: boolean;
    onChange: (text: string) => void;
    readOnly: boolean;
    text: string;
  }
>(function PolicyEditor({ describedBy, findings, id, invalid, onChange, readOnly, text }, ref) {
  const lineCount = Math.max(MIN_LINES, text.split('\n').length);
  const numbers = useMemo(
    () => Array.from({ length: lineCount }, (_, index) => index + 1).join('\n'),
    [lineCount]
  );
  const marks = useMemo(() => {
    const byLine = new Map<number, ShownFinding[]>();
    for (const finding of findings) {
      if (finding.line !== undefined) {
        byLine.set(finding.line, [...(byLine.get(finding.line) ?? []), finding]);
      }
    }
    return [...byLine];
  }, [findings]);
  const metrics = { lineHeight: `${LINE_HEIGHT}px`, paddingBlock: PADDING };

  return (
    <div className="flex max-h-[68vh] items-start overflow-y-auto rounded-[3px] border border-line-strong bg-code font-mono text-xs focus-within:border-[var(--c-accent)]">
      <div
        aria-hidden="true"
        className="relative shrink-0 select-none border-r border-line text-right text-fg-3"
        style={metrics}
      >
        {marks.map(([line, found]) => {
          const isError = found.some(({ tone }) => tone === 'error');
          return (
            <span
              key={line}
              className={`absolute inset-x-0 border-l-[3px] pl-1 text-left font-bold ${
                isError ? 'border-err bg-err-bg text-err' : 'border-warn bg-warn-bg text-warn'
              }`}
              style={{ height: LINE_HEIGHT, top: PADDING + (line - 1) * LINE_HEIGHT }}
              title={
                found.length === 1 ? found[0].message : plural(found.length, 'finding', 'findings')
              }
            >
              {isError ? '×' : '!'}
            </span>
          );
        })}
        <pre className="pointer-events-none relative m-0 pl-5 pr-2 font-mono">{numbers}</pre>
      </div>
      <textarea
        ref={ref}
        id={id}
        aria-describedby={describedBy}
        aria-invalid={invalid}
        autoCapitalize="off"
        autoComplete="off"
        className="m-0 min-w-0 flex-1 resize-none overflow-x-auto overflow-y-hidden whitespace-pre border-0 bg-transparent px-2.5 font-mono text-xs text-fg outline-none"
        readOnly={readOnly}
        rows={lineCount}
        spellCheck={false}
        style={metrics}
        value={text}
        wrap="off"
        onChange={(event) => onChange(event.target.value)}
      />
    </div>
  );
});
