import type { ReactNode } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { isRecordNotFoundError } from '../../api/client';
import { LoadErrorState } from '../../components/ui/PageState';
import { PageHeader } from '../../components/ui/PageHeader';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { appendProjectToPath, getProjectIdFromSearchParams } from '../../utils/projectSearchParams';
import { queryErrorMessage } from '../traceDetail/queryError';
import { runRelation, type RunRelation } from './compareRuns';
import { compareRunsPath } from './journalRunsView';
import { RunComparison } from './RunComparison';
import { useJournalRun } from './useJournalRun';

const NOT_COMPARABLE: Record<Exclude<RunRelation, 'fork'>, { title: string; text: string }> = {
  not_a_fork: {
    title: 'This run is not a fork',
    text: 'This page compares a run with a fork of it. The run in the URL replays no other run.',
  },
  other_source: {
    title: 'These two runs are not a run and its fork',
    text: 'This page compares a run with a fork of it. The fork in the URL replays another run.',
  },
  source_deleted: {
    title: 'The source run was deleted',
    text: 'The steps that this fork replayed are gone, so there is nothing to compare it with.',
  },
};

/**
 * A run and its fork side by side (#273). The URL names both runs, `source` and `fork`, and the
 * page of the rows. Without `source`, the page takes the run that the fork replays.
 */
export function CompareRunsPage() {
  const { search } = useLocation();
  const searchParams = new URLSearchParams(search);
  const projectId = getProjectIdFromSearchParams(searchParams);
  const forkId = searchParams.get('fork') ?? undefined;
  const forkQuery = useJournalRun(forkId);
  const fork = forkQuery.data;
  const relation = fork && runRelation(fork, searchParams.get('source') ?? undefined);
  const sourceId = relation === 'fork' ? fork?.source_run_id : undefined;
  const sourceQuery = useJournalRun(sourceId);
  const source = sourceQuery.data;
  useDocumentTitle(fork ? `Compare · ${fork.name}` : 'Compare');

  const runPath = (runId: string) => appendProjectToPath(`/engine/runs?run=${runId}`, projectId);
  const shell = (children: ReactNode, description?: ReactNode) => (
    <div className="flex min-w-0 flex-1 flex-col">
      <PageHeader
        breadcrumbs={[
          { label: 'Engine runs', to: appendProjectToPath('/engine/runs', projectId) },
          ...(fork ? [{ label: fork.name, to: runPath(fork.id), mono: true }] : []),
          { label: 'Compare' },
        ]}
        description={description}
        title="Run and fork"
      />
      {children}
    </div>
  );

  if (!forkId) {
    return shell(
      <Message title="No fork to compare">
        Open this page from a fork, or from the list of forks of a run, on the Engine runs page.
      </Message>
    );
  }
  for (const [query, noun] of [
    [forkQuery, 'fork'],
    [sourceQuery, 'source run'],
  ] as const) {
    // A failed poll keeps the last answer on screen.
    if (query.error && !query.data) {
      return shell(
        isRecordNotFoundError(query.error) ? (
          <Message title={`The ${noun} was not found`}>
            It does not exist in this project, or it was removed.
          </Message>
        ) : (
          <LoadErrorState retrying={query.isFetching} onRetry={() => void query.refetch()}>
            Could not load the {noun}: {queryErrorMessage(query.error)}
          </LoadErrorState>
        )
      );
    }
  }
  if (fork && relation && relation !== 'fork') {
    const { text, title } = NOT_COMPARABLE[relation];
    return shell(
      <Message title={title}>
        {text}{' '}
        {relation === 'other_source' && fork.source_run_id ? (
          <Link
            className="text-accent hover:underline"
            to={compareRunsPath(fork.source_run_id, fork.id, projectId)}
          >
            Compare the fork with its source run
          </Link>
        ) : null}
      </Message>
    );
  }
  if (!fork || !source) {
    return shell(<p className="m-0 px-5 py-10 text-center text-[13px] text-fg-3">Loading the runs…</p>);
  }
  return shell(
    <RunComparison
      key={fork.id}
      fork={fork}
      nowMs={Math.max(forkQuery.dataUpdatedAt, sourceQuery.dataUpdatedAt)}
      projectId={projectId}
      runPath={runPath}
      source={source}
    />,
    'The steps of both runs, aligned by step key, in the order of the fork.'
  );
}

function Message({ children, title }: { children: ReactNode; title: string }) {
  return (
    <section className="px-5 py-5 text-[13px]">
      <h2 className="m-0 text-base font-semibold text-fg">{title}</h2>
      <p className="m-0 mt-1.5 text-fg-2">{children}</p>
    </section>
  );
}
