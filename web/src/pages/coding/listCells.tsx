/** What the tables of the skills and of the tools have in common. */

import { Link } from 'react-router-dom';
import type { CodingAgentId } from '../../api/coding';
import { CountBar } from './overview';
import { MarkDot, type Mark } from './simple';
import { agentsText, countText, plural } from './words';

export const NAME_LINK =
  'inline-block min-w-0 max-w-full align-bottom font-mono text-[12px] hover:underline';
export const Nothing = () => <span className="text-fg-3">–</span>;

export const Agents = ({ agents }: { agents: readonly CodingAgentId[] }) =>
  agents.length === 0 ? (
    <Nothing />
  ) : (
    <span title={agentsText(agents)} className="text-fg-2">
      {agentsText(agents)}
    </span>
  );

/** Of the same length in each row, so that they can be compared. A narrow window needs the room for the names. */
export const BAR = 'hidden w-[72px] shrink-0 min-[1400px]:block min-[1700px]:w-[120px]';

/** A number with its bar, where that is. */
export const BESIDE_BAR =
  'min-[1400px]:flex min-[1400px]:items-center min-[1400px]:justify-between min-[1400px]:gap-2';

/** In how many of the sessions that had it. */
export function UsedIn({ had, used }: { had: number; used: number }) {
  if (had === 0) return <span className="text-fg-3">In no session</span>;
  return (
    <span className={BESIDE_BAR}>
      <span className={BAR}>
        <CountBar
          hasTrack
          most={had}
          parts={[{ color: 'var(--series-1)', value: used }]}
          says={`Used in ${used} of ${plural(had, 'session')}`}
        />
      </span>
      <span>
        {countText(used)} <span className="text-fg-3">of {countText(had)}</span>
      </span>
    </span>
  );
}

/** A phone has no hover for what is cut, so it takes a second line there. */
const WHOLE_ON_PHONE = 'max-md:whitespace-normal max-md:leading-[1.35]';

/** What is so for it. When there is something to do, a click leads to it. */
export function State({
  children,
  mark,
  name,
  to,
}: {
  children: string;
  mark?: Mark;
  /** For a screen reader. */
  name: string;
  to?: string;
}) {
  if (!to || !mark)
    return (
      <span title={children} className={`text-fg-3 ${WHOLE_ON_PHONE}`}>
        {children}
      </span>
    );
  return (
    <span title={children} className="flex min-w-0 items-center gap-2">
      <MarkDot mark={mark} />
      <Link
        to={to}
        className={`relative truncate font-medium underline decoration-fg-3 underline-offset-[3px] hover:decoration-fg ${WHOLE_ON_PHONE}`}
      >
        {children}
        <span className="sr-only">: {name}</span>
      </Link>
    </span>
  );
}
