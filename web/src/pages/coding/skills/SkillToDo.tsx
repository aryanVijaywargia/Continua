import { useState } from 'react';
import { Link } from 'react-router-dom';
import type { CodingSkillAdvice } from '../../../api/coding';
import { Card, CardHead, LoadError, QUIET_ACTION, Sentence, TEXT_LINK, Waiting } from '../kit';
import { useCodingSkills } from '../queries';
import { useAllTime } from '../view';
import { PATHS, plural, skillPath } from '../words';

const PICK =
  'block max-w-full text-left font-mono text-xs font-medium text-fg underline-offset-[3px] [overflow-wrap:anywhere] hover:underline max-md:-mb-5 max-md:pb-5 max-md:pt-1';

type Group = CodingSkillAdvice['group'];

const GROUPS: ReadonlyArray<{ group: Group; title: string; lead: string }> = [
  { group: 'fix', title: 'Fix', lead: 'Something in these does not work.' },
  {
    group: 'try_without',
    title: 'Try without',
    lead: 'No session used these. Agents can also miss a skill that would help them.',
  },
  {
    group: 'worth_a_test',
    title: 'Worth a test',
    lead: 'Agents open these often. If they help is not known yet.',
  },
];

/** How many skills of a group show before the person asks for more. */
const FIRST = 4;

/** What the person can do with their skills, the most useful first. */
export function SkillToDo({
  picked,
  replace,
}: {
  picked?: string;
  /** Beside the list, a pick is not a page that Back has to go through. */
  replace: boolean;
}) {
  const list = useCodingSkills(useAllTime());
  const { data } = list;
  if (!data) {
    return list.isError ? (
      <LoadError
        title="Could not look at your skills."
        error={list.error}
        onRetry={() => void list.refetch()}
      />
    ) : (
      <Waiting className="h-[220px]" />
    );
  }
  const { notes, reading, skills } = data;
  if (skills.length === 0) return null;
  const fine = skills.filter(({ group }) => group === 'fine').length;
  return (
    <Card labelledBy="skills-to-do">
      <CardHead id="skills-to-do" title="What to do with your skills" note="all time" />
      {reading ? (
        <p role="status" className="m-0 mb-2 text-fg-2">
          Continua is still reading your sessions. What no session used shows up here after that.
        </p>
      ) : null}
      {notes.map((note) => (
        <p key={note.says} className="m-0 mb-2.5 max-w-[76ch] leading-[1.5]">
          <Sentence>{note.says}</Sentence>{' '}
          <span className="text-fg-2">
            <Sentence>{note.do ?? ''}</Sentence>
          </span>
        </p>
      ))}
      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,300px),1fr))] gap-x-8 gap-y-4">
        {GROUPS.map(({ group, lead, title }) => (
          <ToDoGroup
            key={group}
            lead={lead}
            picked={picked}
            replace={replace}
            skills={skills.filter((skill) => skill.group === group)}
            title={title}
          />
        ))}
      </div>
      <p className="m-0 mt-2.5 text-xs text-fg-3">
        {fine === skills.length
          ? 'No skill needs work right now.'
          : fine > 0
            ? `${plural(fine, 'other skill needs', 'other skills need')} nothing.`
            : null}
      </p>
    </Card>
  );
}

/** The card of the skill has the whole sentence, which is the same for all of these two groups. */
function why({ facts, seen }: CodingSkillAdvice): string {
  const { agent: by, kind, says } = facts[0];
  if (kind === 'not_tested') {
    const on = seen.find(({ agent }) => agent === by);
    return on
      ? `The agent opened it in ${on.by_agent} of ${plural(on.sessions, 'session')}.`
      : says;
  }
  if (kind !== 'unused') return says;
  const sessions = seen
    .filter(({ agent }) => facts.some((fact) => fact.kind === 'unused' && fact.agent === agent))
    .reduce((sum, one) => sum + one.sessions, 0);
  return `${plural(sessions, 'session')} had it, and none used it.`;
}

function ToDoGroup({
  lead,
  picked,
  replace,
  skills,
  title,
}: {
  lead: string;
  picked?: string;
  replace: boolean;
  skills: readonly CodingSkillAdvice[];
  title: string;
}) {
  const [all, setAll] = useState(false);
  if (skills.length === 0) return null;
  return (
    <section aria-label={title} className="min-w-0">
      <h3 className="m-0 text-[13px] font-medium">
        {title} <span className="text-xs font-normal tabular-nums text-fg-3">{skills.length}</span>
      </h3>
      <p className="m-0 text-xs leading-[1.5] text-fg-3">{lead}</p>
      <ul className="-mx-2 mb-0 mt-1.5 list-none p-0">
        {skills.slice(0, all ? undefined : FIRST).map((skill) => (
          <li
            key={skill.name}
            className={`rounded-[5px] px-2 py-1.5 leading-[1.5] ${skill.name === picked ? 'bg-sel' : 'hover:bg-hover'}`}
          >
            <Link
              to={skillPath(skill.name)}
              replace={replace}
              aria-current={skill.name === picked ? 'true' : undefined}
              className={PICK}
            >
              {skill.name}
            </Link>
            <span className="block max-w-[76ch] break-words text-fg-2 max-md:pointer-events-none">
              <Sentence>{why(skill)}</Sentence>
            </span>
          </li>
        ))}
      </ul>
      <div className="-mx-2 flex flex-wrap items-center gap-x-4">
        {skills.length > FIRST && !all ? (
          <button type="button" className={QUIET_ACTION} onClick={() => setAll(true)}>
            Show {skills.length - FIRST} more
          </button>
        ) : null}
        {skills.some(({ clean_up }) => clean_up) ? (
          <Link to={PATHS.cleanUp} className={`px-2 text-xs ${TEXT_LINK}`}>
            Switch them off in Clean up
          </Link>
        ) : null}
      </div>
    </section>
  );
}
