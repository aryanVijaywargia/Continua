import type { CodingFinding } from '../../../api/coding';
import { FailedRuns } from '../parts';

/** A small picture of a finding for its row in a list. */
export function FindingPicture({ finding }: { finding: CodingFinding }) {
  const { comparison, not_seen_again, repeated, unmarked_failures, worked_instead } = finding;
  if (unmarked_failures) return <FailedRuns count={comparison?.after ?? unmarked_failures} />;
  if (worked_instead) {
    return (
      <span className="block min-w-0 font-mono text-xs leading-[18px]">
        <span className="block truncate text-err">
          <span aria-hidden="true">✕ </span>
          {worked_instead.failed_command}
        </span>
        <span className="block truncate text-ok">
          <span aria-hidden="true">✓ </span>
          {worked_instead.worked_command}
        </span>
      </span>
    );
  }
  if (repeated) {
    return (
      <span className="block min-w-0 font-mono text-xs leading-[18px] text-fg-2">
        {(repeated.commands ?? [repeated.request]).map((line) => (
          <span key={line} className="block truncate">
            {line}
          </span>
        ))}
      </span>
    );
  }
  return not_seen_again ? <SessionStrip sessions={not_seen_again.sessions} /> : null;
}

/** One mark for each session that used the command: red where it failed. */
function SessionStrip({
  sessions,
}: Pick<NonNullable<CodingFinding['not_seen_again']>, 'sessions'>) {
  return (
    <span aria-hidden="true" className="flex gap-[3px]">
      {sessions.map(({ failed, session_id }) => (
        <span
          key={session_id}
          className={`h-[18px] w-[11px] ${failed > 0 ? 'bg-err' : 'border border-line-strong'}`}
        />
      ))}
    </span>
  );
}
