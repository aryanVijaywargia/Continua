import { Link } from 'react-router-dom';
import type { CodingFinding } from '../../api/coding';
import { DateTime } from '../../components/ui/DateTime';
import { PageHeader } from '../../components/ui/PageHeader';
import { LoadErrorState } from '../../components/ui/PageState';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { FailedRuns, FailedRunsLegend, SectionTitle } from './parts';
import { useCodingFindings } from './queries';
import { AGENT_NAMES, comparisonText, findingPath, findingTitle, plural } from './words';

const GROUPS: ReadonlyArray<{ state: CodingFinding['decision']['state']; title: string }> = [
  { state: 'open', title: 'Open' },
  { state: 'applied', title: 'You applied the change' },
  { state: 'rejected', title: 'Not useful for you' },
];

export function FindingsPage() {
  useDocumentTitle('Findings');
  const findingsQuery = useCodingFindings();
  const findings = findingsQuery.data?.findings;

  return (
    <>
      <PageHeader
        title="Findings"
        description="Problems that came back in your sessions, each with one change that can stop it."
      />
      {findingsQuery.isError ? (
        <LoadErrorState onRetry={() => void findingsQuery.refetch()}>
          Could not load the findings: {findingsQuery.error.message}
        </LoadErrorState>
      ) : findings?.length === 0 ? (
        <p className="px-5 py-10 text-[13px] text-fg-2">
          No problem came back often enough to show here.
        </p>
      ) : findings ? (
        <div className="px-5 pb-16 pt-4">
          <FailedRunsLegend />
          {GROUPS.map(({ state, title }) => {
            const group = findings.filter((finding) => finding.decision.state === state);
            return group.length > 0 ? (
              <section key={state} aria-labelledby={`findings-${state}`} className="mt-7">
                <SectionTitle id={`findings-${state}`}>{title}</SectionTitle>
                <ul className="m-0 mt-2 list-none border-t border-line-strong p-0">
                  {group.map((finding) => (
                    <FindingItem key={finding.id} finding={finding} />
                  ))}
                </ul>
              </section>
            ) : null;
          })}
        </div>
      ) : null}
    </>
  );
}

function FindingItem({ finding }: { finding: CodingFinding }) {
  const { comparison, decision } = finding;
  const counted = comparison?.after ?? finding;
  return (
    <li>
      <Link
        to={findingPath(finding.id)}
        className="group grid gap-x-8 gap-y-2 border-b border-line py-3.5 hover:bg-hover md:grid-cols-[minmax(0,1fr)_minmax(0,340px)]"
      >
        <span className="min-w-0">
          <span className="block text-[15px] font-medium leading-5 text-fg group-hover:text-accent">
            {findingTitle(finding)}
          </span>
          <span className="mt-1 block text-xs text-fg-2">
            {finding.repository.name}, {AGENT_NAMES[finding.agent]},{' '}
            {plural(finding.session_count, 'session')}, last seen{' '}
            <DateTime relative value={finding.last_seen_at} />
          </span>
          {comparison ? (
            <span className="mt-1 block text-[13px] text-fg">{comparisonText(comparison)}</span>
          ) : null}
          {decision.state === 'rejected' ? (
            <span className="mt-1 block text-[13px] text-fg">Your reason: {decision.reason}</span>
          ) : null}
        </span>
        <span>
          <FailedRuns count={counted} />
          {comparison ? <span className="mt-1.5 block text-xs text-fg-3">since the change</span> : null}
        </span>
      </Link>
    </li>
  );
}
