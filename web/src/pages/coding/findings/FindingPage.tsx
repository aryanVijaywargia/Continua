import { useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import type {
  CodingCheckCount,
  CodingComparison,
  CodingFindingCase,
  CodingFindingDetail,
  CodingFindingKind,
} from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  Action,
  BackLink,
  Card,
  CardHead,
  DUO,
  HERO,
  InBar,
  LoadError,
  PAGE,
  STACK,
  Waiting,
} from '../kit';
import { ROOMY } from './look';
import { NotHere } from '../NotHere';
import { FailedRuns, FailedRunsLegend } from '../parts';
import { fullName } from '../projectLook';
import { useCodingFinding, useTitleOf } from '../queries';
import {
  AGENT_NAMES,
  comparisonText,
  findingTitle,
  isOpen,
  PATHS,
  plural,
  sinceChangeText,
  stepPath,
} from '../words';
import { WhatHappens } from './WhatHappens';
import { WhatToDo } from './WhatToDo';

const CASES_SHOWN = 8;

export function FindingPage() {
  const { id = '' } = useParams();
  const findingQuery = useCodingFinding(id);
  const detail = findingQuery.data;
  useDocumentTitle(detail ? findingTitle(detail.finding) : 'Finding');

  if (findingQuery.error instanceof ApiError && findingQuery.error.status === 404) {
    return (
      <NotHere title="Suggestion not found" linkLabel="All suggestions" linkTo={PATHS.suggestions}>
        Its sessions may have been deleted, or Continua no longer keeps their text.
      </NotHere>
    );
  }
  if (detail) return <FindingContent key={id} detail={detail} />;
  return (
    <div className={PAGE}>
      {findingQuery.isError ? (
        <LoadError
          title="Could not load the suggestion."
          error={findingQuery.error}
          onRetry={() => void findingQuery.refetch()}
        />
      ) : (
        <div className={DUO}>
          <Waiting className="h-[320px]" />
          <Waiting className="h-[320px]" />
        </div>
      )}
    </div>
  );
}

function FindingContent({ detail }: { detail: CodingFindingDetail }) {
  const { cases, finding } = detail;
  return (
    <div className={PAGE}>
      <InBar>
        <BackLink to={isOpen(finding) ? PATHS.suggestions : PATHS.done}>All suggestions</BackLink>
      </InBar>
      {/* The change comes right after what happens, and stands beside all of it on a wide screen. */}
      <div className={`${DUO} min-[1417px]:grid-rows-[auto_1fr]`}>
        <Card className={ROOMY}>
          <h1 className={HERO}>{findingTitle(finding)}</h1>
          <p className="m-0 mt-1 text-xs text-fg-3">
            {fullName(finding.repository)}, {AGENT_NAMES[finding.agent]},{' '}
            {plural(finding.session_count, 'session')}, last seen{' '}
            <DateTime relative value={finding.last_seen_at} />
          </p>
          <WhatHappens cases={cases} finding={finding} />
        </Card>
        <WhatToDo finding={finding} />
        <div className={`${STACK} min-[1417px]:col-start-1`}>
          {finding.comparison ? (
            <BeforeAfter comparison={finding.comparison} decidedAt={finding.decision.decided_at} />
          ) : null}
          {finding.since_change ? (
            <Card labelledBy="since-change">
              <CardHead id="since-change" title="Since the change" />
              <p className="m-0">{sinceChangeText(finding)}</p>
            </Card>
          ) : null}
          <Cases cases={cases} kind={finding.kind} total={detail.case_total} />
        </div>
      </div>
    </div>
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
    <Card labelledBy="before-after">
      <CardHead id="before-after" title="Before and after the change" />
      <p className="m-0">{comparisonText(comparison)}</p>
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
    </Card>
  );
}

function Side({ count, label }: { count: CodingCheckCount; label: string }) {
  return (
    <>
      <span className="font-medium">{label}</span>
      <div className="min-w-0">
        {count.failed > 0 ? <FailedRuns count={count} /> : null}
        <p className={`m-0 ${count.failed > 0 ? 'mt-2' : ''}`}>
          {count.failed === 0
            ? 'No failed checks yet.'
            : `${count.unmarked} of ${plural(count.failed, 'failed check')} had no error mark.`}
          {count.failed > count.unmarked
            ? ` The log marks the other ${count.failed - count.unmarked}.`
            : null}
        </p>
        <p className="m-0 mt-0.5 text-xs text-fg-3">
          Continua understood {count.understood} of{' '}
          {plural(count.understood + count.unknown, 'run')}.
        </p>
      </div>
    </>
  );
}

const CASE_TITLES: Record<CodingFindingKind, (total: number) => string> = {
  unmarked_failures: (total) => `${plural(total, 'run')} without a mark`,
  worked_instead: (total) => `${plural(total, 'run')} that failed`,
  repeated: (total) => `${plural(total, 'time')} in your sessions`,
  not_seen_again: (total) => `${plural(total, 'run')} that failed`,
};

function Cases({
  cases,
  kind,
  total,
}: {
  cases: CodingFindingCase[];
  kind: CodingFindingKind;
  total: number;
}) {
  const titleOf = useTitleOf();
  const [showAll, setShowAll] = useState(false);
  const shown = showAll ? cases : cases.slice(0, CASES_SHOWN);
  return (
    <Card labelledBy="cases">
      <CardHead id="cases" title={CASE_TITLES[kind](total)} />
      <ul className="-mx-2 my-0 list-none p-0">
        {shown.map((entry) => (
          <li key={entry.step.step_id} className="border-t border-line first:border-t-0">
            <Link to={stepPath(entry.step)} className="block rounded-[6px] p-2 hover:bg-hover">
              <span className="flex items-baseline justify-between gap-3">
                <span className="truncate font-medium">
                  {titleOf({ last_activity_at: entry.at, title: entry.session_title })}
                </span>
                <span className="shrink-0 text-xs text-fg-3">
                  {entry.after_change ? 'after the change, ' : ''}
                  <DateTime relative value={entry.at} />
                </span>
              </span>
              <span className="block truncate font-mono text-xs text-fg-2">{entry.command}</span>
              {entry.evidence ? (
                <span className="block truncate font-mono text-xs text-err">{entry.evidence}</span>
              ) : null}
            </Link>
          </li>
        ))}
      </ul>
      {cases.length > shown.length ? (
        <Action className="mt-2" onClick={() => setShowAll(true)}>
          Show all {cases.length}
        </Action>
      ) : null}
      {total > cases.length && shown.length === cases.length ? (
        <p className="m-0 mt-2 text-xs text-fg-3">The newest {cases.length}.</p>
      ) : null}
    </Card>
  );
}
