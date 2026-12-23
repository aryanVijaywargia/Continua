import { Link } from 'react-router-dom';
import type { CodingOverview } from '../../../api/coding';
import { TEXT_LINK } from '../kit';
import { fullName } from '../projectLook';
import { useSomeCodingSessions } from '../queries';
import { sessionsPath } from '../sessionsSearch';
import { useCodingView } from '../view';
import { problemsByCount, sessionPath, stepPath, type ProblemFact } from '../words';

/** The numbers of the period in one sentence, with a way to what shows it. */
export function InShort({ overview: { done, wrong } }: { overview: CodingOverview }) {
  const { without_results = 0 } = done.total;
  const sessions = done.total.sessions - without_results;
  if (sessions === 0 && without_results > 0) {
    return 'The agent of these sessions keeps no results, so Continua cannot see what went wrong.';
  }
  const kind = problemsByCount(wrong.kinds)[0]?.kind;
  if (wrong.sessions === 0) {
    return sessions === 1
      ? 'The one session here did not get stuck or end on a failed check.'
      : `None of these ${sessions.toLocaleString('en-US')} sessions got stuck or ended on a failed check.`;
  }
  return (
    <>
      <strong className="font-semibold text-fg">
        {wrong.sessions.toLocaleString('en-US')} of {sessions.toLocaleString('en-US')}
      </strong>{' '}
      {sessions === 1 ? 'session' : 'sessions'} had a problem.
      {kind ? (
        <>
          {' '}
          Most often the agent {IN_SENTENCE[kind]}. <LatestProof kind={kind} />
        </>
      ) : null}
    </>
  );
}

const IN_SENTENCE: Record<ProblemFact, string> = {
  ended_failing: 'ended on a check that still failed',
  failed_again: 'kept running a command that failed',
  said_passed: 'said that the tests pass, and no test run showed it',
  unmarked_failures: 'got no error for a check that failed',
  blocked_calls: 'was stopped again and again',
};

function LatestProof({ kind }: { kind: ProblemFact }) {
  const { query: scope } = useCodingView();
  const { data, isError } = useSomeCodingSessions({ ...scope, fact: kind, limit: 1 });
  const session = data?.sessions[0];
  if (!session) {
    return isError ? (
      <Link to={sessionsPath({ fact: kind })} className={TEXT_LINK}>
        See the sessions
      </Link>
    ) : null;
  }
  const step = session.facts.find((fact) => fact.kind === kind)?.step;
  return (
    <>
      <Link to={step ? stepPath(step) : sessionPath(session.id)} className={TEXT_LINK}>
        Open the latest one
      </Link>
      , in {fullName(session.repository)}
    </>
  );
}
