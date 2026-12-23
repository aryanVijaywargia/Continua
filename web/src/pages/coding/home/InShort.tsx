import { Link } from 'react-router-dom';
import type { CodingOverview } from '../../../api/coding';
import { TEXT_LINK } from '../kit';
import { fullName } from '../projectLook';
import { useSomeCodingSessions } from '../queries';
import { sessionsPath } from '../sessionsSearch';
import { Answer } from '../simple';
import { useCodingView } from '../view';
import { problemsByCount, sessionPath, stepPath, type ProblemFact } from '../words';

/** How well the period went in one sentence, and with a way to what shows it. */
export function InShort({ overview: { done, wrong } }: { overview: CodingOverview }) {
  const { without_results = 0 } = done.total;
  const sessions = done.total.sessions - without_results;
  if (sessions === 0 && without_results > 0) {
    return (
      <Answer more="The agent of these sessions keeps no results.">
        Continua cannot see what went wrong
      </Answer>
    );
  }
  const of = `${sessions.toLocaleString('en-US')} ${sessions === 1 ? 'session' : 'sessions'}`;
  if (wrong.sessions === 0) {
    return (
      <Answer more="None got stuck or ended on a failed check.">{`No problem seen in ${of}`}</Answer>
    );
  }
  const kind = problemsByCount(wrong.kinds)[0]?.kind;
  return (
    <Answer
      more={
        kind ? (
          <>
            Most often the agent {IN_SENTENCE[kind]}. <LatestProof kind={kind} />
          </>
        ) : null
      }
    >
      {`${wrong.sessions.toLocaleString('en-US')} of ${of} had a problem`}
    </Answer>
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
