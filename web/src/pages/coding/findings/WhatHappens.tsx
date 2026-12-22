import { useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import type { CodingFinding, CodingFindingCase, CodingReviewRequest } from '../../../api/coding';
import { formatDateTime } from '../../../utils/format';
import { Action, Code, QUIET_ACTION, SECOND_ACTION, SectionTitle, TEXT_LINK } from '../kit';
import { FailedRuns, FailedRunsLegend } from '../parts';
import { useReviewCodingFinding } from '../queries';
import { Block } from '../suggestions/parts';
import { plural, sessionPath } from '../words';
import { ReasonForm } from './ReasonForm';

/** What came back, in words, with a picture and one example. */
export function WhatHappens({
  cases,
  finding,
}: {
  cases: CodingFindingCase[];
  finding: CodingFinding;
}) {
  return (
    <section aria-labelledby="what-happens" className="mt-5">
      <SectionTitle id="what-happens">
        {finding.kind === 'not_seen_again' ? 'What happened' : 'What happens'}
      </SectionTitle>
      {finding.unmarked_failures ? <UnmarkedFailures cases={cases} finding={finding} /> : null}
      {finding.worked_instead ? <WorkedInstead cases={cases} {...finding.worked_instead} /> : null}
      {finding.repeated ? <Repeated {...finding.repeated} /> : null}
      {finding.not_seen_again ? <NotSeenAgain {...finding.not_seen_again} /> : null}
      {finding.trial || finding.review ? <Review finding={finding} /> : null}
    </section>
  );
}

const TEXT = 'm-0 mt-1.5 max-w-[76ch] leading-[1.5]';

function UnmarkedFailures({
  cases,
  finding,
}: {
  cases: CodingFindingCase[];
  finding: CodingFinding;
}) {
  const { unmarked_failures: failures, comparison } = finding;
  const example = cases.find((entry) => entry.feeds_pipe && entry.command) ?? cases[0];
  if (!failures) return null;
  return (
    <>
      <p className={TEXT}>
        The output of these runs shows a failure. The log has no error mark.
        {failures.feeds_pipe > 0 ? (
          <>
            {' '}
            In{' '}
            {failures.feeds_pipe === failures.unmarked
              ? 'all of them'
              : `${failures.feeds_pipe} of the ${failures.unmarked}`}
            , the check writes into a pipe. The shell then returns the result of the last command in
            the pipe, not the result of <Code>{failures.check}</Code>.
          </>
        ) : null}
      </p>
      {comparison ? null : (
        <div className="mt-4 space-y-2.5">
          <FailedRuns count={failures} />
          <FailedRunsLegend />
        </div>
      )}
      {example?.command ? <Example command={example.command} evidence={example.evidence} /> : null}
    </>
  );
}

function Example({ command, evidence }: { command: string; evidence?: string }) {
  return (
    <figure className="m-0 mt-4">
      <figcaption className="mb-1.5 text-xs text-fg-3">From one of your sessions</figcaption>
      <Block>
        <Command>{command}</Command>
        <div className="text-err">{evidence}</div>
      </Block>
    </figure>
  );
}

function Command({ children }: { children: string }) {
  return (
    <div>
      <span className="select-none text-fg-3">$ </span>
      {children}
    </div>
  );
}

function WorkedInstead({
  cases,
  failed_command,
  failed_sessions,
  within,
  worked_command,
  worked_sessions,
}: NonNullable<CodingFinding['worked_instead']> & {
  cases: CodingFindingCase[];
}) {
  const evidence = cases.find((entry) => entry.evidence)?.evidence;
  return (
    <>
      <p className={TEXT}>
        In {worked_sessions} of {plural(failed_sessions, 'session')}, another command worked within
        the next {within} commands. The next session does not know this and can start with the same
        error.
      </p>
      <div className="mt-4 grid gap-3 md:grid-cols-2">
        <Block>
          <div className="font-sans font-medium text-err">Failed</div>
          <Command>{failed_command}</Command>
          {evidence ? <div className="text-err">{evidence}</div> : null}
        </Block>
        <Block>
          <div className="font-sans font-medium text-ok">Worked soon after it</div>
          <Command>{worked_command}</Command>
        </Block>
      </div>
    </>
  );
}

function Repeated({ commands, request, times }: NonNullable<CodingFinding['repeated']>) {
  if (!commands) {
    return (
      <>
        <p className={TEXT}>You typed this request {plural(times, 'time')}.</p>
        <blockquote className="m-0 mt-3">
          <Block>{request}</Block>
        </blockquote>
      </>
    );
  }
  return (
    <>
      <p className={TEXT}>
        The agents ran {commands.length === 1 ? 'this command' : 'these commands in this order'}{' '}
        {plural(times, 'time')}.
      </p>
      <Block className="mt-3">
        <ol className="m-0 list-none p-0">
          {commands.map((command) => (
            <li key={command}>
              <Command>{command}</Command>
            </li>
          ))}
        </ol>
      </Block>
    </>
  );
}

function NotSeenAgain({
  command,
  sessions,
  sessions_since,
}: NonNullable<CodingFinding['not_seen_again']>) {
  return (
    <>
      <p className={TEXT}>
        Not seen in the last {plural(sessions_since, 'session')} that used <Code>{command}</Code>.
      </p>
      <ol className="m-0 mt-4 flex list-none flex-wrap gap-1 p-0">
        {sessions.map(({ at, failed, session_id }) => (
          <li key={session_id}>
            <Link
              to={sessionPath(session_id)}
              aria-label={`Session of ${formatDateTime(at)}, ${failed > 0 ? 'failed' : 'did not fail'}`}
              className={`block h-9 w-7 rounded-[3px] hover:opacity-70 max-md:h-10 ${failed > 0 ? 'bg-err' : 'border border-line-strong'}`}
            />
          </li>
        ))}
      </ol>
      <p className="m-0 mt-2 text-xs text-fg-2">
        One mark for each session that used the command, the newest on the right. Red is a session
        where it failed.
      </p>
    </>
  );
}

function Review({ finding: { id, review } }: { finding: CodingFinding }) {
  const save = useReviewCodingFinding(id);
  const [step, setStep] = useState<'read' | 'choose' | 'wrong'>(review ? 'read' : 'choose');
  const reviewRef = useRef<HTMLDivElement>(null);
  const go = (next: typeof step) => {
    setStep(next);
    // The button that had the focus goes away.
    reviewRef.current?.focus();
  };
  const send = (body: CodingReviewRequest) =>
    save.mutate(body, {
      onSuccess: () => {
        go(body.verdict === 'none' ? 'choose' : 'read');
      },
    });
  return (
    <div
      ref={reviewRef}
      tabIndex={-1}
      className="mt-5 max-w-[62ch] text-fg-2 focus-visible:!outline-none"
    >
      {review && step === 'read' ? (
        <p role="status" className="m-0">
          You said that this is {review.verdict}
          {review.reason ? `: ${review.reason}` : ''}.{' '}
          <button type="button" className={TEXT_LINK} onClick={() => go('choose')}>
            Change this
          </button>
        </p>
      ) : step === 'wrong' ? (
        <ReasonForm
          busy={save.isPending}
          label="What is wrong here?"
          first={review?.reason}
          onCancel={() => go(review ? 'read' : 'choose')}
          onSave={(reason) => send({ verdict: 'wrong', reason })}
        />
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          <span className="mr-1">Is this finding right?</span>
          <Action busy={save.isPending} onClick={() => send({ verdict: 'right' })}>
            Right
          </Action>
          <button type="button" className={SECOND_ACTION} onClick={() => setStep('wrong')}>
            Wrong
          </button>
          {review ? (
            <button
              type="button"
              className={QUIET_ACTION}
              onClick={() => send({ verdict: 'none' })}
            >
              Take my answer back
            </button>
          ) : null}
        </div>
      )}
      {save.isError ? (
        <p role="alert" className="m-0 mt-2 text-err">
          {save.error.message}
        </p>
      ) : null}
    </div>
  );
}
