import { Link } from 'react-router-dom';
import type { CodingFinding } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { PageHeader } from '../../../components/ui/PageHeader';
import { LoadErrorState } from '../../../components/ui/PageState';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { FailedRunsLegend, SectionTitle } from '../parts';
import { useCodingFindings } from '../queries';
import {
  AGENT_NAMES,
  comparisonText,
  FINDING_KINDS,
  findingPath,
  findingTitle,
  plural,
} from '../words';
import { FindingPicture } from './FindingPicture';

interface Group {
  title: string;
  has: (finding: CodingFinding) => boolean;
}

/** The open findings by kind, and then the ones that the user has decided on. */
const GROUPS: readonly Group[] = [
  ...FINDING_KINDS.map(
    ({ kind, title }): Group => ({
      title,
      has: (finding) => finding.kind === kind && finding.decision.state === 'open',
    })
  ),
  { title: 'You made the change', has: ({ decision }) => decision.state === 'applied' },
  { title: 'Not useful for you', has: ({ decision }) => decision.state === 'rejected' },
];

export function FindingsPage() {
  useDocumentTitle('Findings');
  const findingsQuery = useCodingFindings();
  const findings = findingsQuery.data?.findings;

  return (
    <>
      <PageHeader
        title="Findings"
        description="What came back in your sessions, and what you can change or make from it."
      />
      {findingsQuery.isError ? (
        <LoadErrorState onRetry={() => void findingsQuery.refetch()}>
          Could not load the findings: {findingsQuery.error.message}
        </LoadErrorState>
      ) : findings?.length === 0 ? (
        <p className="px-5 py-10 text-[13px] text-fg-2">
          Nothing came back often enough to show here.
        </p>
      ) : findings ? (
        <div className="px-5 pb-16 pt-4">
          {GROUPS.map(({ has, title }) => {
            const group = findings.filter(has);
            const hasChecks = group.some((finding) => finding.unmarked_failures);
            return group.length > 0 ? (
              <section key={title} aria-label={title} className="mb-9">
                <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1">
                  <SectionTitle>{title}</SectionTitle>
                  {hasChecks ? <FailedRunsLegend /> : null}
                </div>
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
          <FindingPicture finding={finding} />
          {comparison ? (
            <span className="mt-1.5 block text-xs text-fg-3">since the change</span>
          ) : null}
        </span>
      </Link>
    </li>
  );
}
