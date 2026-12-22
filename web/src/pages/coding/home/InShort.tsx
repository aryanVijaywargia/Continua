import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingOverview } from '../../../api/coding';
import { Label, Planned, Sentence } from '../kit';
import { useCodingClaims, useSomeCodingSessions } from '../queries';
import { useCodingView, type Period } from '../view';
import {
  longDuration,
  plural,
  problemsByCount,
  proofPath,
  sessionPath,
  stepPath,
  type ProblemFact,
} from '../words';
import { BEFORE } from './compare';

const OPENINGS: Record<Period, string> = {
  today: 'Today',
  '7d': 'In the last 7 days',
  '30d': 'In the last 30 days',
  all: 'In all the time that Continua knows',
};

/** The numbers of the period as a few sentences, each with a way to what shows it. */
export function InShort({ overview }: { overview: CodingOverview }) {
  const { period, query } = useCodingView();
  // Its sentence comes last, so the numbers do not wait for it.
  const { data: seen } = useCodingClaims(query);
  const { done, previous, wrong } = overview;
  const { active_ms, sessions } = done.total;
  const kind = problemsByCount(wrong.kinds)[0]?.kind;
  const claim = seen?.claims.find(
    ({ proof, still_true }) => proof.length > 0 && still_true !== 'no'
  );
  const before = BEFORE[period];

  return (
    <section aria-labelledby="in-short">
      <Label>
        <span id="in-short">In short</span>
      </Label>
      <p className="m-0 mt-2 max-w-[58ch] text-[17px] leading-[1.5] text-fg">
        {sessions === 0 ? (
          `${OPENINGS[period]} your agents did not work here.`
        ) : (
          <>
            {OPENINGS[period]} your agents worked in {plural(sessions, 'session')}
            {done.by_project.length > 1 ? ` of ${done.by_project.length} projects` : ''}, with{' '}
            {longDuration(active_ms)} of agent time.{' '}
            {wrong.sessions === 0 ? (
              'None of them got stuck or ended on a failed check. '
            ) : (
              <>
                {wrong.sessions} of them had a problem
                {previous && before
                  ? `, ${wrong.sessions === previous.with_problems ? 'the same as' : wrong.sessions > previous.with_problems ? 'up from' : 'down from'} ${previous.with_problems} ${before}`
                  : ''}
                .{' '}
                {kind ? (
                  <>
                    Most often, the agent {IN_SENTENCE[kind]}. <LatestProof kind={kind} />{' '}
                  </>
                ) : null}
              </>
            )}
            {claim ? (
              <>
                Over all time: <Sentence>{claim.says}</Sentence>{' '}
                <Proof to={proofPath(claim.proof[0])}>proof</Proof>
              </>
            ) : null}
          </>
        )}
      </p>
      <p className="m-0 mt-2 max-w-[62ch] text-[12.5px] leading-[1.45] text-fg-3">
        Counted from your sessions. Agents that work at the same time each add to the agent time.
        The same as a summary written by AI: <Planned />
      </p>
    </section>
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
  const session = useSomeCodingSessions({ ...scope, fact: kind, limit: 1 }).data?.sessions[0];
  if (!session) return null;
  const step = session.facts.find((fact) => fact.kind === kind)?.step;
  return <Proof to={step ? stepPath(step) : sessionPath(session.id)}>proof</Proof>;
}

function Proof({ children, to }: { children: ReactNode; to: string }) {
  return (
    <Link
      to={to}
      className="mr-0.5 inline-block rounded-[5px] border border-line-strong px-[5px] align-[2px] text-xs font-bold leading-[1.5] text-accent hover:border-accent max-md:px-2 max-md:py-1"
    >
      {children}
    </Link>
  );
}
