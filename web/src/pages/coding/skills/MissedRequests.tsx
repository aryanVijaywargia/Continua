import { Link } from 'react-router-dom';
import { DateTime } from '../../../components/ui/DateTime';
import { Label, TEXT_LINK } from '../kit';
import { useCodingMissed } from '../queries';
import { useAllTime } from '../view';
import { sessionPath } from '../words';

const SHOWN = 3;

/**
 * Requests that share words with a skill that nobody opened there. Words are a weak sign, so the
 * page asks the person, and shows nothing when there are none.
 */
export function MissedRequests({ heading, name }: { heading: 'h2' | 'h3'; name: string }) {
  const { data } = useCodingMissed(name, useAllTime());
  if (!data || data.requests.length === 0) return null;
  return (
    <>
      <Label as={heading} className="mt-5">
        Would it have helped here?
      </Label>
      <p className="m-0 mt-1 text-fg-2">
        These requests share words with the skill, and nobody opened it. If it was made for one of
        them, say in its description more clearly when to use it.
      </p>
      <ul aria-label="Requests that it may fit" className="m-0 mt-1.5 list-none p-0">
        {data.requests.slice(0, SHOWN).map(({ at, prompt, session_id, words }) => (
          <li key={`${session_id} ${at}`} className="border-t border-line py-2 leading-[1.5]">
            <Link to={sessionPath(session_id)} className={`break-words ${TEXT_LINK}`}>
              {prompt}
            </Link>
            <span className="block text-xs text-fg-3">
              <DateTime relative value={at} />
              {words.length > 0 ? ` · same words: ${words.join(', ')}` : null}
            </span>
          </li>
        ))}
      </ul>
    </>
  );
}
