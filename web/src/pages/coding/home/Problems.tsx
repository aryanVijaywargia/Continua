import { Link } from 'react-router-dom';
import type { CodingOverview, CodingProblemGroup } from '../../../api/coding';
import { MAIN_ACTION, SECOND_ACTION, SectionTitle, TEXT_LINK } from '../kit';
import { FINDING_OF } from '../problemFinding';
import { useSomeCodingSessions } from '../queries';
import { useSuggestions } from '../suggestions/useSuggestions';
import { useCodingView } from '../view';
import {
  draftPath,
  findingPath,
  isProblemFact,
  PATHS,
  plural,
  PROBLEM_WORDS,
  sessionPath,
  stepPath,
  UNTITLED_SESSION,
  whenInSentence,
  whenText,
  type ProblemFact,
} from '../words';

const LISTED = 3;
const PROJECTS_NAMED = 3;

/** What went wrong, the most common first. */
export function Problems({ overview: { wrong } }: { overview: CodingOverview }) {
  return (
    <section aria-labelledby="problems" className="mt-7">
      <SectionTitle id="problems">Problems, grouped by what happened</SectionTitle>
      {wrong.sessions === 0 ? (
        <p className="m-0 mt-4 rounded-[10px] bg-good px-5 py-7 font-semibold text-ok">
          Continua saw no problem in the sessions that you are looking at.
        </p>
      ) : (
        <>
          <p className="m-0 mt-1 max-w-[70ch] text-[13px] text-fg-2">
            The most common first. A session can be in more than one group. When something comes
            back in a project, Continua can write a skill or an eval against it.
          </p>
          <div className="mt-3.5">
            {wrong.kinds.map((group) =>
              isProblemFact(group.kind) ? (
                <Group key={group.kind} group={group} kind={group.kind} />
              ) : null
            )}
          </div>
        </>
      )}
    </section>
  );
}

function Group({ group, kind }: { group: CodingProblemGroup; kind: ProblemFact }) {
  const { advanced, projects, query } = useCodingView();
  const { data } = useSomeCodingSessions({
    ...query,
    fact: kind,
    limit: LISTED,
  });
  const { open } = useSuggestions();
  const { title, why } = PROBLEM_WORDS[kind];
  const where = (data?.facets.repositories ?? []).filter(
    ({ value }) => projects.length === 0 || projects.includes(value)
  );
  const latest = data?.sessions[0];
  const step = latest?.facts.find((fact) => fact.kind === kind)?.step;
  const finding = open.find(
    (suggestion) => suggestion.finding && suggestion.finding.kind === FINDING_OF[kind]
  )?.finding;
  const drafts = finding && !finding.drafts_off ? finding.drafts : [];

  return (
    <article className="flex flex-wrap gap-x-[26px] gap-y-2.5 border-t border-line py-[22px]">
      <div className="w-[92px]">
        <div className="text-[40px] font-extrabold leading-none tracking-[-0.025em] tabular-nums text-err">
          {group.sessions}
        </div>
        <div className="mt-1 text-[12.5px] text-fg-3">
          {group.sessions === 1 ? 'session' : 'sessions'}
        </div>
      </div>
      <div className="min-w-0 flex-[1_1_300px]">
        <h3 className="m-0 text-[17px] font-bold leading-[1.3]">{title}</h3>
        <p className="m-0 mt-1 max-w-[66ch] leading-[1.5] text-fg-2">{why}</p>
        {where.length > 0 ? (
          <p className="m-0 mt-2 text-[13px] text-fg-3">
            Where:{' '}
            <span className="text-fg-2">
              {where
                .slice(0, PROJECTS_NAMED)
                .map(({ count, label, value }) => `${label ?? value} (${count})`)
                .join(', ')}
              {where.length > PROJECTS_NAMED
                ? ` and ${plural(where.length - PROJECTS_NAMED, 'more project')}`
                : ''}
            </span>
          </p>
        ) : null}
        {advanced ? (
          <ul className="m-0 mt-3 list-none space-y-1 p-0">
            {data?.sessions.map((session) => (
              <li key={session.id} className="flex flex-wrap items-baseline gap-x-3">
                <span className="w-[132px] text-[12.5px] text-fg-3">
                  {whenText(session.last_activity_at)}
                </span>
                <Link to={sessionPath(session.id)} className="font-semibold hover:underline">
                  {session.title ?? UNTITLED_SESSION}
                </Link>
                <span className="text-[12.5px] text-fg-3">{session.repository.name}</span>
              </li>
            ))}
            <li>
              <Link to={`${PATHS.sessions}?fact=${kind}`} className={`text-[13px] ${TEXT_LINK}`}>
                See {group.sessions === 1 ? 'the session' : `all ${group.sessions} sessions`}
              </Link>
            </li>
          </ul>
        ) : latest ? (
          <p className="m-0 mt-2.5 text-[13px] text-fg-3">
            Proof:{' '}
            <Link to={step ? stepPath(step) : sessionPath(latest.id)} className={TEXT_LINK}>
              open the latest one
            </Link>
            , {whenInSentence(latest.last_activity_at)} in {latest.repository.name}
          </p>
        ) : null}
        {finding ? (
          <div className="mt-4 flex flex-wrap items-center gap-2">
            <Link to={findingPath(finding.id)} className={MAIN_ACTION}>
              What to change in {finding.repository.name}
            </Link>
            {drafts.map((draft) => (
              <Link key={draft} to={draftPath(finding.id, draft)} className={SECOND_ACTION}>
                {draft === 'skill' ? 'Create a skill' : 'Create an eval'}
              </Link>
            ))}
          </div>
        ) : null}
      </div>
    </article>
  );
}
