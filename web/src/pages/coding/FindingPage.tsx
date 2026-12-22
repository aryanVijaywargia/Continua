import { useId, useState, type FormEvent } from 'react';
import { Link, useParams } from 'react-router-dom';
import type {
  CodingCheckCount,
  CodingComparison,
  CodingFinding,
  CodingFindingCase,
  CodingFindingDetail,
} from '../../api/coding';
import { ApiError } from '../../api/client';
import { CopyButton } from '../../components/CopyButton';
import { Btn } from '../../components/DebuggerKit';
import { DateTime } from '../../components/ui/DateTime';
import { PageHeader } from '../../components/ui/PageHeader';
import { LoadErrorState, NotFoundState } from '../../components/ui/PageState';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { FailedRuns, FailedRunsLegend, SectionTitle, WithCode } from './parts';
import { useCodingFinding, useDecideCodingFinding } from './queries';
import {
  AGENT_NAMES,
  comparisonText,
  findingTitle,
  plural,
  stepPath,
  UNTITLED_SESSION,
} from './words';

const CASES_SHOWN = 8;
const MAX_REASON = 500;

export function FindingPage() {
  const { id = '' } = useParams();
  const findingQuery = useCodingFinding(id);
  const detail = findingQuery.data;
  useDocumentTitle(detail ? findingTitle(detail.finding) : 'Finding');

  if (detail) return <FindingContent key={id} detail={detail} />;
  if (findingQuery.error instanceof ApiError && findingQuery.error.status === 404) {
    return (
      <NotFoundState
        title="Finding not found"
        description="The sessions that showed this problem may have been deleted."
        linkLabel="All findings"
        linkTo="/agents/findings"
      />
    );
  }
  return findingQuery.isError ? (
    <LoadErrorState onRetry={() => void findingQuery.refetch()}>
      Could not load the finding: {findingQuery.error.message}
    </LoadErrorState>
  ) : null;
}

function FindingContent({ detail }: { detail: CodingFindingDetail }) {
  const { cases, finding } = detail;
  const example = cases.find((entry) => entry.feeds_pipe && entry.command) ?? cases[0];
  return (
    <>
      <PageHeader
        breadcrumbs={[{ label: 'Findings', to: '/agents/findings' }, { label: finding.repository.name }]}
        title={findingTitle(finding)}
        description={
          <>
            {finding.repository.name}, {AGENT_NAMES[finding.agent]},{' '}
            {plural(finding.session_count, 'session')}, last seen{' '}
            <DateTime relative value={finding.last_seen_at} />
          </>
        }
      />
      <div className="grid gap-x-12 gap-y-9 px-5 pb-16 pt-5 xl:grid-cols-[minmax(0,1fr)_minmax(0,460px)]">
        <div className="min-w-0 space-y-9">
          {finding.comparison ? (
            <BeforeAfter comparison={finding.comparison} decidedAt={finding.decision.decided_at} />
          ) : null}
          <section aria-labelledby="what-happens">
            <SectionTitle id="what-happens">What happens</SectionTitle>
            <p className="m-0 mt-2 max-w-[62ch] text-[14px] leading-[22px] text-fg">
              The output of these runs shows a failure. The log has no error mark.
              {finding.feeds_pipe > 0 ? (
                <>
                  {' '}
                  In {finding.feeds_pipe} of the {finding.unmarked}, the check writes into a pipe.
                  The shell then returns the result of the last command in the pipe, not the result
                  of <span className="font-mono text-[13px]">{finding.check}</span>.
                </>
              ) : null}
            </p>
            {finding.comparison ? null : (
              <div className="mt-4 space-y-2.5">
                <FailedRuns count={finding} />
                <FailedRunsLegend />
              </div>
            )}
            {example?.command ? <Example entry={example} /> : null}
          </section>
          <Cases cases={cases} total={detail.case_total} />
        </div>
        <Change finding={finding} />
      </div>
    </>
  );
}

function Example({ entry }: { entry: CodingFindingCase }) {
  const command = entry.command ?? '';
  const pipeAt = entry.feeds_pipe ? command.indexOf('|') : -1;
  const check = pipeAt === -1 ? command : command.slice(0, pipeAt);
  return (
    <figure className="m-0 mt-5 rounded-[3px] bg-code px-3.5 py-3 font-mono text-xs leading-[19px]">
      <div className="break-words text-fg">
        <span className="select-none text-fg-3">$ </span>
        {check}
        {pipeAt === -1 ? null : (
          <span className="border-b-2 border-warn">{command.slice(pipeAt)}</span>
        )}
      </div>
      <div className="break-words text-err">{entry.evidence}</div>
      <figcaption className="mt-2 font-sans text-xs text-fg-2">
        {pipeAt === -1
          ? 'From one of your sessions.'
          : 'From one of your sessions. The shell returns the result of the underlined part.'}
      </figcaption>
    </figure>
  );
}

function Change({ finding }: { finding: CodingFinding }) {
  const { change, decision } = finding;
  const decide = useDecideCodingFinding(finding.id);
  const [rejecting, setRejecting] = useState(false);

  return (
    <section
      aria-labelledby="the-change"
      className="self-start border-t-2 border-fg bg-panel px-4 pb-5 pt-4 xl:sticky xl:top-5"
    >
      <div className="flex items-baseline justify-between gap-3">
        <SectionTitle id="the-change">What to change</SectionTitle>
        {finding.trial ? (
          <span className="text-xs text-warn" title="Nobody has proven yet that this change helps.">
            trial, not proven yet
          </span>
        ) : null}
      </div>
      <p className="m-0 mt-2 text-[13px] text-fg-2">
        Put this into <span className="font-mono text-xs text-fg">{change.put_in}</span> of{' '}
        {finding.repository.name}:
      </p>
      <p className="m-0 mt-2.5 border-l-[3px] border-accent py-0.5 pl-3 text-[15px] leading-6 text-fg">
        <WithCode text={change.text} />
      </p>
      <CopyButton
        value={change.text}
        idleLabel="Copy the change"
        successLabel="Copied"
        errorLabel="Could not copy"
        className="mt-3.5 h-8 min-w-[132px] !border-transparent !bg-[var(--fg)] !text-[13px] font-semibold !text-[var(--ground)] hover:opacity-90"
      />
      <p className="m-0 mt-2 text-xs text-fg-3">Continua does not change your files.</p>

      <div className="mt-5 border-t border-line pt-4">
        {decision.state === 'open' ? (
          rejecting ? (
            <RejectForm
              busy={decide.isPending}
              onCancel={() => setRejecting(false)}
              onReject={(reason) =>
                decide.mutate(
                  { state: 'rejected', reason },
                  { onSuccess: () => setRejecting(false) }
                )
              }
            />
          ) : (
            <>
              <p className="m-0 text-[13px] text-fg-2">
                Say when you have made the change. Continua then compares the checks before and
                after.
              </p>
              <div className="mt-3 flex flex-wrap gap-2">
                <Btn
                  kind="secondary"
                  busy={decide.isPending}
                  onClick={() => decide.mutate({ state: 'applied' })}
                >
                  I applied this
                </Btn>
                <Btn onClick={() => setRejecting(true)}>Not useful</Btn>
              </div>
            </>
          )
        ) : (
          <div role="status" className="text-[13px] text-fg">
            {decision.state === 'applied' ? (
              <>
                You applied this: <DateTime value={decision.decided_at} />.
              </>
            ) : (
              <>Not useful for you: {decision.reason}</>
            )}{' '}
            <button
              type="button"
              className="text-accent hover:underline"
              onClick={() => decide.mutate({ state: 'open' })}
            >
              Take this back
            </button>
          </div>
        )}
        {decide.isError ? (
          <p role="alert" className="m-0 mt-2 text-[13px] text-err">
            {decide.error.message}
          </p>
        ) : null}
      </div>
    </section>
  );
}

function RejectForm({
  busy,
  onCancel,
  onReject,
}: {
  busy: boolean;
  onCancel: () => void;
  onReject: (reason: string) => void;
}) {
  const id = useId();
  const [reason, setReason] = useState('');
  const [missing, setMissing] = useState(false);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const text = reason.trim();
    setMissing(!text);
    if (text) onReject(text);
  };
  return (
    <form onSubmit={submit} noValidate>
      <label htmlFor={id} className="block text-[13px] font-medium text-fg">
        Why is this not useful?
      </label>
      <textarea
        id={id}
        autoFocus
        rows={3}
        maxLength={MAX_REASON}
        value={reason}
        aria-invalid={missing}
        aria-describedby={missing ? `${id}-missing` : undefined}
        onChange={(event) => {
          setReason(event.target.value);
          setMissing(false);
        }}
        className="mt-1.5 w-full resize-y rounded-[3px] border border-line-strong bg-ground px-2.5 py-2 text-[13px] text-fg outline-none focus-visible:ring-2 focus-visible:ring-accent aria-[invalid=true]:border-err"
      />
      {missing ? (
        <p id={`${id}-missing`} role="alert" className="m-0 mt-1 text-xs text-err">
          Write a reason first. A few words are enough.
        </p>
      ) : null}
      <div className="mt-2.5 flex gap-2">
        <Btn type="submit" kind="secondary" busy={busy}>
          Save the reason
        </Btn>
        <Btn type="button" onClick={onCancel}>
          Cancel
        </Btn>
      </div>
    </form>
  );
}

function BeforeAfter({
  comparison,
  decidedAt,
}: {
  comparison: CodingComparison;
  decidedAt?: string;
}) {
  return (
    <section aria-labelledby="before-after">
      <SectionTitle id="before-after">Before and after the change</SectionTitle>
      <p className="m-0 mt-2 text-[14px] text-fg">{comparisonText(comparison)}</p>
      <div className="mt-4 grid grid-cols-[56px_minmax(0,1fr)] gap-x-4 gap-y-5">
        <Side label="Before" count={comparison.before} />
        <div className="col-span-2 -my-1 flex items-center gap-3 text-xs text-fg-3">
          <span className="h-px flex-1 bg-line-strong" />
          you applied the change, <DateTime relative value={decidedAt} />
          <span className="h-px flex-1 bg-line-strong" />
        </div>
        <Side label="After" count={comparison.after} />
      </div>
      <div className="mt-4">
        <FailedRunsLegend />
      </div>
    </section>
  );
}

function Side({ count, label }: { count: CodingCheckCount; label: string }) {
  return (
    <>
      <span className="text-[13px] font-medium text-fg">{label}</span>
      <div className="min-w-0">
        {count.failed > 0 ? <FailedRuns count={count} /> : null}
        <p className={`m-0 text-[13px] text-fg ${count.failed > 0 ? 'mt-2' : ''}`}>
          {count.failed === 0
            ? 'No failed checks yet.'
            : `${count.unmarked} of ${plural(count.failed, 'failed check')} had no error mark.`}
        </p>
        <p className="m-0 mt-0.5 text-xs text-fg-3">
          Continua understood {count.understood} of{' '}
          {plural(count.understood + count.unknown, 'run')}.
        </p>
      </div>
    </>
  );
}

function Cases({ cases, total }: { cases: CodingFindingCase[]; total: number }) {
  const [showAll, setShowAll] = useState(false);
  const shown = showAll ? cases : cases.slice(0, CASES_SHOWN);
  return (
    <section aria-labelledby="cases">
      <SectionTitle id="cases">{plural(total, 'run')} without a mark</SectionTitle>
      <ul className="m-0 mt-2 list-none border-t border-line-strong p-0">
        {shown.map((entry) => (
          <li key={entry.step.step_id}>
            <Link
              to={stepPath(entry.step)}
              className="group block border-b border-line py-2 hover:bg-hover"
            >
              <span className="flex items-baseline justify-between gap-3">
                <span className="truncate text-[13px] font-medium text-fg group-hover:text-accent">
                  {entry.session_title ?? UNTITLED_SESSION}
                </span>
                <span className="shrink-0 font-mono text-xs text-fg-3">
                  {entry.after_change ? 'after the change, ' : ''}
                  <DateTime relative value={entry.at} />
                </span>
              </span>
              <span className="block truncate font-mono text-xs text-fg-2">{entry.command}</span>
              <span className="block truncate font-mono text-xs text-err">{entry.evidence}</span>
            </Link>
          </li>
        ))}
      </ul>
      {cases.length > shown.length ? (
        <Btn className="mt-3" kind="secondary" size="sm" onClick={() => setShowAll(true)}>
          Show all {cases.length}
        </Btn>
      ) : null}
      {total > cases.length && shown.length === cases.length ? (
        <p className="m-0 mt-3 text-xs text-fg-3">The newest {cases.length} runs.</p>
      ) : null}
    </section>
  );
}
