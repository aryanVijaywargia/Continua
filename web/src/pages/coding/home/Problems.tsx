import { Link } from 'react-router-dom';
import type { CodingOverview } from '../../../api/coding';
import { Card, CardHead, LoadError, MAIN_ACTION, SECOND_ACTION, TEXT_LINK, Waiting } from '../kit';
import { findingFor } from '../problemFinding';
import { fullName, useProjects } from '../projectLook';
import { useSomeCodingSessions } from '../queries';
import { sessionsPath } from '../sessionsSearch';
import { useSuggestions } from '../suggestions/useSuggestions';
import { useCodingView } from '../view';
import {
  draftPath,
  findingPath,
  findingTitle,
  plural,
  PROBLEM_WORDS,
  problemsByCount,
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
  if (wrong.sessions === 0) return null;
  return (
    <Card labelledBy="problems">
      <CardHead
        id="problems"
        title="What happened"
        note="A session can be in more than one group"
      />
      <div className="divide-y divide-line">
        {problemsByCount(wrong.kinds).map(({ kind, sessions }) => (
          <Group key={kind} count={sessions} kind={kind} />
        ))}
      </div>
    </Card>
  );
}

function Group({ count, kind }: { count: number; kind: ProblemFact }) {
  const { advanced, projects, query } = useCodingView();
  const { data, error, isError, isFetching, refetch } = useSomeCodingSessions({
    ...query,
    fact: kind,
    limit: LISTED,
  });
  const { openFindings } = useSuggestions();
  const known = useProjects().projects;
  const nameOf = (id: string) => {
    const project = known?.find((each) => each.id === id);
    return project && fullName(project);
  };
  const { title, why } = PROBLEM_WORDS[kind];
  const where = (data?.facets.repositories ?? []).filter(
    ({ value }) => projects.length === 0 || projects.includes(value)
  );
  const latest = data?.sessions[0];
  const step = latest?.facts.find((fact) => fact.kind === kind)?.step;
  const [finding] = (data?.sessions ?? []).flatMap((session) => {
    const fact = session.facts.find((each) => each.kind === kind);
    return (fact && findingFor(fact, session, openFindings)) ?? [];
  });
  const drafts = finding && !finding.drafts_off ? finding.drafts : [];

  return (
    <article className="flex gap-x-4 py-3 first:pt-1.5 last:pb-1">
      <div className="w-[52px] shrink-0">
        <div className="text-lg font-semibold leading-[1.3] text-err">{count}</div>
        <div className="text-xs text-fg-3">{count === 1 ? 'session' : 'sessions'}</div>
      </div>
      <div className="min-w-0 flex-1">
        <h3 className="m-0 text-[13px] font-semibold">{title}</h3>
        <p className="m-0 mt-0.5 max-w-[92ch] text-fg-2">{why}</p>
        {where.length > 0 ? (
          <p className="m-0 mt-1 text-xs text-fg-3">
            Where:{' '}
            {where
              .slice(0, PROJECTS_NAMED)
              .map(
                ({ count: sessions, label, value }) =>
                  `${nameOf(value) ?? label ?? value} (${sessions})`
              )
              .join(', ')}
            {where.length > PROJECTS_NAMED
              ? ` and ${plural(where.length - PROJECTS_NAMED, 'more project')}`
              : ''}
          </p>
        ) : null}
        {!data ? (
          isError ? (
            <div className="mt-2">
              <LoadError
                title="Could not load its sessions."
                error={error}
                onRetry={() => void refetch()}
                retrying={isFetching}
              />
            </div>
          ) : (
            <Waiting className={`mt-2 !border-0 !bg-soft ${advanced ? 'h-[108px]' : 'h-[18px]'}`} />
          )
        ) : advanced ? (
          <ul className="m-0 mt-2 list-none space-y-0.5 p-0">
            {data.sessions.map((session) => (
              <li key={session.id} className="flex flex-wrap items-baseline gap-x-3">
                <span className="w-[124px] text-xs text-fg-3">
                  {whenText(session.last_activity_at)}
                </span>
                <Link
                  to={sessionPath(session.id)}
                  className="font-medium underline-offset-[3px] hover:underline max-md:py-1.5"
                >
                  {session.title ?? UNTITLED_SESSION}
                </Link>
                <span className="text-xs text-fg-3">{fullName(session.repository)}</span>
              </li>
            ))}
            <li className="pt-1">
              <Link to={sessionsPath({ fact: kind })} className={`text-xs ${TEXT_LINK}`}>
                See {count === 1 ? 'the session' : `all ${count} sessions`}
              </Link>
            </li>
          </ul>
        ) : latest ? (
          <p className="m-0 mt-1 text-xs text-fg-3">
            Proof:{' '}
            <Link to={step ? stepPath(step) : sessionPath(latest.id)} className={TEXT_LINK}>
              open the latest one
            </Link>
            , {whenInSentence(latest.last_activity_at)} in {fullName(latest.repository)}
          </p>
        ) : null}
        {finding ? (
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <p className="m-0 w-full text-fg-2">
              This comes back in {fullName(finding.repository)}: {findingTitle(finding)}.
            </p>
            <Link to={findingPath(finding.id)} className={MAIN_ACTION}>
              What to change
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
