import type { ReactNode } from 'react';
import { NavLink } from 'react-router-dom';
import type { CodingSession } from '../../../api/coding';
import { useTitleOf } from '../queries';
import {
  isProblemFact,
  problemOf,
  PROBLEM_WORDS,
  sessionPath,
  shortAge,
  whenText,
} from '../words';

/** A session in the side menu. */
export function SessionLink({
  className,
  now,
  project,
  session,
}: {
  className: string;
  now: Date;
  /** Stands above the title, for a list of more than one project. */
  project?: ReactNode;
  session: CodingSession;
}) {
  const kind = problemOf(session)?.kind;
  const title = useTitleOf()(session);
  const problem = kind && isProblemFact(kind) ? PROBLEM_WORDS[kind].short : undefined;
  const end = (
    <>
      {problem ? <RedDot label={problem} /> : null}
      <span className="min-w-[22px] shrink-0 text-right text-xs font-normal tabular-nums text-fg-3">
        {shortAge(session.last_activity_at, now)}
      </span>
    </>
  );
  return (
    <NavLink
      to={sessionPath(session.id)}
      end
      title={[title, whenText(session.last_activity_at), problem].filter(Boolean).join('\n')}
      className={`rounded-[6px] px-2 hover:bg-hover aria-[current=page]:bg-sel aria-[current=page]:text-fg ${className}`}
    >
      {project ? (
        <span className="mb-0.5 flex items-center gap-[7px] text-xs text-fg-2">
          {project}
          <span className="flex-1" />
          {end}
        </span>
      ) : null}
      <span className="min-w-0 flex-1 truncate">{title}</span>
      {project ? null : end}
    </NavLink>
  );
}

/** A problem, in a list where there is no room for its words. */
export function RedDot({ className = '', label }: { className?: string; label: string }) {
  return (
    <span
      role="img"
      aria-label={label}
      className={`h-1.5 w-1.5 shrink-0 rounded-full bg-alarm ${className}`}
    />
  );
}
