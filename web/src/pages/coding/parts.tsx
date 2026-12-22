import type { ReactNode } from 'react';
import type {
  CodingAgentId,
  CodingCheckCount,
  CodingFact,
  CodingFactKind,
  CodingFinding,
  CodingMatch,
  CodingStep,
} from '../../api/coding';
import { AGENT_NAMES, factText, plural } from './words';

/** Above this many failed checks, one square stands for several. */
const MAX_SQUARES = 40;

const FACT_TONES: Record<CodingFactKind, string> = {
  unmarked_failures: 'bg-err',
  long_wait: 'bg-warn',
  blocked_calls: 'bg-warn',
  subagent_output: 'bg-bar',
  compacted: 'bg-bar',
};

export function AgentName({ agent }: { agent: CodingAgentId }) {
  return <span className="whitespace-nowrap">{AGENT_NAMES[agent]}</span>;
}

/** One line that says what is worth a look, with a small square in the tone of its weight. */
export function FactLine({ fact }: { fact: CodingFact }) {
  const text = factText(fact);
  return (
    <span className="flex min-w-0 items-center gap-2 text-xs text-fg" title={text}>
      <span aria-hidden="true" className={`h-[7px] w-[7px] shrink-0 ${FACT_TONES[fact.kind]}`} />
      <span className="truncate">{text}</span>
    </span>
  );
}

/** A found text with what is around it. */
export function MatchText({ match }: { match: CodingMatch }) {
  // The end of what is before it, so the found text itself is in view.
  const letters = Array.from(match.before);
  const before = letters.length > 24 ? `…${letters.slice(-24).join('')}` : match.before;
  return (
    <>
      {before}
      <mark className="bg-sel font-medium text-fg underline decoration-[var(--mark)] decoration-2 underline-offset-2">
        {match.text}
      </mark>
      {match.after}
    </>
  );
}

/** Says that nobody has shown yet that a finding is right, or that its advice helps. */
export function TrialMark({ finding }: { finding: CodingFinding }) {
  return finding.trial ? (
    <span className="text-xs text-warn" title="Not proven yet. Look at the runs before you use it.">
      trial
    </span>
  ) : null;
}

/**
 * The failed runs of a check, one square each: filled for a run without an error mark, and an
 * outline for a run that the log marks as failed.
 */
export function FailedRuns({ count }: { count: Pick<CodingCheckCount, 'failed' | 'unmarked'> }) {
  const each = Math.max(1, Math.ceil(count.failed / MAX_SQUARES));
  const filled = Math.ceil(count.unmarked / each);
  const outlined = Math.ceil((count.failed - count.unmarked) / each);
  return (
    <span
      role="img"
      aria-label={`${plural(count.failed, 'failed run')}, ${count.unmarked} without an error mark`}
      title={each > 1 ? `One square is ${each} runs.` : undefined}
      className="flex flex-wrap gap-[3px]"
    >
      {Array.from({ length: filled }, (_, index) => (
        <span key={`filled-${index}`} className="h-[11px] w-[11px] bg-err" />
      ))}
      {Array.from({ length: outlined }, (_, index) => (
        <span key={`outlined-${index}`} className="h-[11px] w-[11px] border border-line-strong" />
      ))}
    </span>
  );
}

export function FailedRunsLegend() {
  return (
    <span className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-2">
      <span className="inline-flex items-center gap-1.5">
        <span aria-hidden="true" className="h-[11px] w-[11px] bg-err" />
        failed, the log has no error mark
      </span>
      <span className="inline-flex items-center gap-1.5">
        <span aria-hidden="true" className="h-[11px] w-[11px] border border-line-strong" />
        failed, and the log says so
      </span>
    </span>
  );
}

/** What the log and the output say about one check, side by side when they differ. */
export function CheckResult({ check }: { check: NonNullable<CodingStep['check']> }) {
  if (check.unmarked) {
    return (
      <span className="inline-flex shrink-0 overflow-hidden rounded-[3px] border border-err-line text-[11px] leading-[17px]">
        <span className="bg-panel px-1.5 text-fg-2">log: no mark</span>
        <span className="bg-err px-1.5 font-medium text-panel">output: failed</span>
      </span>
    );
  }
  const tone = { passed: 'text-ok', failed: 'text-err', unknown: 'text-fg-3' }[check.verdict];
  const label = { passed: 'passed', failed: 'failed', unknown: 'result not clear' }[check.verdict];
  return <span className={`shrink-0 text-[11px] font-medium ${tone}`}>{label}</span>;
}

/** Text with `code` parts, as the change to copy has them. */
export function WithCode({ text }: { text: string }) {
  return (
    <>
      {text.split('`').map((part, index) =>
        index % 2 === 1 ? (
          <code key={index} className="rounded-[3px] bg-code px-1 font-mono text-[0.92em]">
            {part}
          </code>
        ) : (
          part
        )
      )}
    </>
  );
}

/** The one button or link of a panel that the page is about, and the ones beside it. */
export const MAIN_ACTION =
  'inline-flex h-8 items-center justify-center rounded-md !border-transparent !bg-[var(--fg)] px-3 !text-[13px] font-semibold !text-[var(--ground)] hover:opacity-90';
export const SECOND_ACTION =
  'inline-flex h-8 items-center justify-center rounded-md border border-line-strong bg-panel px-3 text-[13px] font-medium text-fg hover:border-fg-3';

export function SectionTitle({ children, id }: { children: ReactNode; id?: string }) {
  return (
    <h2
      id={id}
      className="m-0 font-condensed text-[17px] font-semibold tracking-[-0.005em] text-fg"
    >
      {children}
    </h2>
  );
}

/** A select that shows its filter name while nothing is chosen. */
export function FilterSelect({
  label,
  onChange,
  options,
  value,
}: {
  label: string;
  onChange: (value: string | undefined) => void;
  options: ReadonlyArray<{ value: string; label: string; count?: number }>;
  value?: string;
}) {
  return (
    <select
      aria-label={label}
      value={value ?? ''}
      onChange={(event) => onChange(event.target.value || undefined)}
      className={`h-7 w-[122px] rounded-[3px] border bg-panel px-1.5 text-xs outline-none focus-visible:ring-2 focus-visible:ring-accent ${
        value ? 'border-fg-3 font-medium text-fg' : 'border-line-strong text-fg-2'
      }`}
    >
      <option value="">{label}: all</option>
      {options.map((option) => (
        <option key={option.value} value={option.value}>
          {option.label}
          {option.count == null ? '' : ` (${option.count})`}
        </option>
      ))}
    </select>
  );
}
