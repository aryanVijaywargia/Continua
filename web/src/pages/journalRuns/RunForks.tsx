import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, type To } from 'react-router-dom';
import { fetchRuns, releaseRun, type Run } from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { DateTime } from '../../components/ui/DateTime';
import { StatusPill } from '../../components/ui/StatusPill';
import { ENGINE_RUNS_POLL_MS, plural } from '../engineRuns/engineRunsView';
import { queryErrorMessage } from '../traceDetail/queryError';
import { compareRunsPath, forkCommandPrefix } from './journalRunsView';

/** The most armed runs with the name of a run that the panel reads to find its forks. */
const ARMED_FORKS_LIMIT = 200;
/** The most forks with calls of their own that the panel lists, the newest. */
const STARTED_FORKS_LIMIT = 20;

const linkClass = 'font-mono text-accent hover:underline [overflow-wrap:anywhere]';

/** Release ("go live"): the replay run drops the rest of its replay set. */
function ReleaseButton({ run }: { run: Run }) {
  const queryClient = useQueryClient();
  const mutation = useMutation({
    mutationFn: () => releaseRun(run.id),
    onSettled: () =>
      Promise.all(
        ['journal-run', 'journal-runs', 'journal-forks'].map((key) =>
          queryClient.invalidateQueries({ queryKey: [key] })
        )
      ),
  });
  return (
    <span className="inline-flex flex-wrap items-center gap-2">
      <Btn
        kind="secondary"
        size="sm"
        type="button"
        aria-label={`Release fork ${run.id}`}
        disabled={mutation.isPending}
        onClick={() => mutation.mutate()}
      >
        {mutation.isPending ? 'Releasing…' : 'Release'}
      </Btn>
      {mutation.error ? (
        <span role="alert" className="text-err">
          Could not release the fork: {queryErrorMessage(mutation.error)}
        </span>
      ) : null}
    </span>
  );
}

/** How to start an agent on an armed fork without a launch command. */
export function ForkStartHint({ runId }: { runId: string }) {
  return (
    <>
      <code className="font-mono [overflow-wrap:anywhere]">
        {forkCommandPrefix(runId)}&lt;command&gt;
      </code>
      , or set <code className="font-mono">CONTINUA_RUN_ID={runId}</code> in the environment of the
      agent
    </>
  );
}

/** Where a replay run comes from, how far it replays, and its Release action. */
export function ForkLineage({
  projectId,
  run,
  runTo,
}: {
  projectId?: string;
  run: Run;
  runTo: (runId: string) => To;
}) {
  if (run.mode !== 'replay') {
    return null;
  }
  const overrides = run.overrides?.length ?? 0;
  return (
    <section aria-label="Fork" className="grid gap-1.5 rounded-[3px] border border-line px-3 py-2 text-xs">
      <p className="m-0">
        Fork of{' '}
        {run.source_run_id ? (
          <Link className={linkClass} to={runTo(run.source_run_id)}>
            {run.source_run_id}
          </Link>
        ) : (
          'a run that was deleted'
        )}
        {run.replay_through_seq === undefined
          ? ', replaying all its steps'
          : `, replaying steps 1 to ${run.replay_through_seq}`}
        {overrides > 0 ? ` with ${plural(overrides, 'edited output', 'edited outputs')}` : ''}.
      </p>
      {run.status === 'armed' ? (
        <p className="m-0 text-fg-2">
          No agent has joined this fork yet. Start one with <ForkStartHint runId={run.id} />.
        </p>
      ) : run.source_run_id ? (
        <Link
          className="justify-self-start text-accent hover:underline"
          to={compareRunsPath(run.source_run_id, run.id, projectId)}
        >
          Compare with the source run
        </Link>
      ) : null}
      {run.replay_released ? (
        <p className="m-0 text-fg-2">Released: the rest of the replay set was dropped, and calls run live.</p>
      ) : !run.ended_at ? (
        <div className="flex flex-wrap items-center gap-2">
          <ReleaseButton run={run} />
          <span className="text-fg-2">
            Drops the rest of the replay set: later calls run live under the normal policy.
          </span>
        </div>
      ) : null}
    </section>
  );
}

/** The forks of the run that wait for an agent, each with its Release action. */
export function ArmedForks({ run, runTo }: { run: Run; runTo: (runId: string) => To }) {
  // A fork has the name of its source; the list has no filter by source.
  const query = useQuery({
    queryKey: ['journal-forks', run.id, run.name],
    queryFn: () =>
      fetchRuns({
        status: 'armed',
        name: run.name,
        metadataOnly: true,
        limit: ARMED_FORKS_LIMIT,
        offset: 0,
      }),
    enabled: run.status !== 'armed',
    refetchInterval: ENGINE_RUNS_POLL_MS,
  });
  const forks = (query.data?.runs ?? []).filter((fork) => fork.source_run_id === run.id);
  if (forks.length === 0) {
    return null;
  }
  return (
    <section aria-label="Armed forks" className="grid gap-1.5 text-xs">
      <h3 className="m-0 text-[11px] uppercase tracking-[0.04em] text-fg-3">
        Armed forks · {forks.length}
      </h3>
      <ul className="m-0 grid list-none gap-1.5 p-0">
        {forks.map((fork) => (
          <li key={fork.id} className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <Link className={linkClass} to={runTo(fork.id)}>
              {fork.id}
            </Link>
            <span className="text-fg-2">
              through step {fork.replay_through_seq ?? 'last'} · <DateTime value={fork.created_at} />
            </span>
            {fork.replay_released ? <span className="text-fg-2">released</span> : <ReleaseButton run={fork} />}
          </li>
        ))}
      </ul>
    </section>
  );
}

/** The forks of the run that an agent joined, each with a link that compares it with the run. */
export function StartedForks({
  projectId,
  run,
  runTo,
}: {
  projectId?: string;
  run: Run;
  runTo: (runId: string) => To;
}) {
  const query = useQuery({
    queryKey: ['journal-forks', run.id],
    queryFn: () =>
      fetchRuns({ sourceRunId: run.id, metadataOnly: true, limit: STARTED_FORKS_LIMIT, offset: 0 }),
    enabled: run.status !== 'armed',
    refetchInterval: ENGINE_RUNS_POLL_MS,
  });
  const listed = query.data?.runs ?? [];
  const forks = listed.filter((fork) => fork.status !== 'armed');
  const older = (query.data?.total ?? 0) - listed.length;
  if (forks.length === 0) {
    return null;
  }
  return (
    <section aria-label="Started forks" className="grid gap-1.5 text-xs">
      <h3 className="m-0 text-[11px] uppercase tracking-[0.04em] text-fg-3">
        Started forks · {forks.length}
      </h3>
      <ul className="m-0 grid list-none gap-1.5 p-0">
        {forks.map((fork) => (
          <li key={fork.id} className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <Link className={linkClass} to={runTo(fork.id)}>
              {fork.id}
            </Link>
            <StatusPill className="text-xs" status={fork.status} />
            <span className="text-fg-2">
              through step {fork.replay_through_seq ?? 'last'} · <DateTime value={fork.created_at} />
            </span>
            <Link
              aria-label={`Compare with fork ${fork.id}`}
              className="text-accent hover:underline"
              to={compareRunsPath(run.id, fork.id, projectId)}
            >
              Compare
            </Link>
          </li>
        ))}
      </ul>
      {older > 0 ? (
        <p className="m-0 text-fg-2">
          {plural(older, 'older fork is', 'older forks are')} not in this list.
        </p>
      ) : null}
    </section>
  );
}
