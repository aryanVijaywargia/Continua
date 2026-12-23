import { useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ArrowUpRight, Database, Inbox } from 'lucide-react';
import { useLocation } from 'react-router-dom';
import { fetchPendingGates, type Gate, type GateList } from '../api/client';
import { Btn } from '../components/DebuggerKit';
import { PageHeader } from '../components/ui/PageHeader';
import { LoadErrorState } from '../components/ui/PageState';
import { useDocumentTitle } from '../hooks/useDocumentTitle';
import { appendProjectToPath, getProjectIdFromSearchParams } from '../utils/projectSearchParams';
import { ApprovalCard } from './approvals/ApprovalCard';
import { MAX_LISTED_GATES, hasNoGates, isByExpiry, mergeGates } from './approvals/approvalsView';
import { EmptyRunsState } from './engineRuns/EmptyRunsState';
import { ENGINE_RUNS_POLL_MS } from './engineRuns/engineRunsView';
import { JOURNAL_GATES_KEY } from './journalRuns/useGateDecision';
import { queryErrorMessage } from './traceDetail/queryError';

const APPROVALS_GUIDE_URL = 'https://www.continua.in/docs/guides/agents/approvals';

/** The inbox: the calls of all runs of the project that wait for a decision. It only reads. */
export function ApprovalsPage() {
  useDocumentTitle('Approvals');
  const projectId = getProjectIdFromSearchParams(new URLSearchParams(useLocation().search));

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        description={`Calls of agents that wait for your decision. The list refreshes every ${ENGINE_RUNS_POLL_MS / 1000}s.`}
        title="Approvals"
      />
      {/* Another project has other gates: the cards of this one go. */}
      <PendingGates key={projectId} projectId={projectId} />
    </div>
  );
}

function PendingGates({ projectId }: { projectId?: string }) {
  const query = useQuery({
    queryKey: [...JOURNAL_GATES_KEY, 'pending', projectId ?? null],
    queryFn: () => fetchPendingGates(MAX_LISTED_GATES),
    // A list of an earlier visit would show gates that are decided by now.
    gcTime: 0,
    refetchInterval: ({ state }) => (hasNoGates(state.error) ? false : ENGINE_RUNS_POLL_MS),
  });
  const { data: list, error } = query;
  const [shown, setShown] = useState<{ list?: GateList; gates: Gate[] }>({ gates: [] });
  const summaryRef = useRef<HTMLParagraphElement>(null);
  if (list && list !== shown.list) {
    setShown({ list, gates: mergeGates(shown.gates, list.gates) });
  }

  if (hasNoGates(error)) {
    return (
      <EmptyRunsState
        state="engine-unavailable"
        icon={Database}
        title="This server has no approvals"
        body={
          <>
            Approvals need a server that stores its data in SQLite. This one stores it in Postgres.
            To use approvals, start the server without{' '}
            <code className="font-mono text-xs">DATABASE_URL</code>.
          </>
        }
      />
    );
  }

  const listed = new Set(list?.gates.map((gate) => gate.id));
  const hasFinished = shown.gates.some((gate) => !listed.has(gate.id));
  const isSorted = isByExpiry(shown.gates.filter((gate) => listed.has(gate.id)));
  return (
    <>
      {error ? (
        <LoadErrorState
          className="px-5 pt-3"
          retrying={query.isFetching}
          onRetry={() => void query.refetch()}
        >
          Could not load the approvals: {queryErrorMessage(error)}
        </LoadErrorState>
      ) : null}
      {query.isPending ? (
        <p className="px-5 py-10 text-center text-[13px] text-fg-3">Loading the approvals...</p>
      ) : !list ? null : shown.gates.length === 0 ? (
        <EmptyRunsState
          state="empty-project"
          icon={Inbox}
          title="No call waits for a decision"
          body="A call appears here when Continua holds it: a write that an armed fork holds, a write of a replay that differs from its recording, or a write that may have run already."
        >
          <a
            className="inline-flex items-center gap-1 text-xs font-medium text-accent hover:underline"
            href={APPROVALS_GUIDE_URL}
            rel="noreferrer"
            target="_blank"
          >
            Read about approvals
            <ArrowUpRight aria-hidden="true" className="h-3 w-3" />
          </a>
        </EmptyRunsState>
      ) : (
        <div className="grid max-w-4xl gap-3 px-5 pb-10 pt-3.5">
          <div className="flex min-h-7 flex-wrap items-center gap-2 text-xs text-fg-2">
            <p ref={summaryRef} tabIndex={-1} className="m-0 outline-none">
              {list.total === 0
                ? 'No call waits any more.'
                : list.total > list.gates.length
                  ? `${list.total} pending. These ${list.gates.length} expire first.`
                  : `${list.total} pending. ${
                      isSorted ? 'The first to expire is at the top.' : 'A new one expires before others above it.'
                    }`}
            </p>
            {hasFinished || !isSorted ? (
              <Btn
                className="ml-auto"
                kind="secondary"
                size="sm"
                type="button"
                onClick={() => {
                  setShown({ list, gates: list.gates });
                  // This button goes away.
                  summaryRef.current?.focus();
                }}
              >
                {hasFinished ? 'Clear finished' : 'Sort by expiry'}
              </Btn>
            ) : null}
          </div>
          <ul aria-label="Calls that wait" className="m-0 grid list-none gap-3 p-0">
            {shown.gates.map((gate) => (
              <ApprovalCard
                key={gate.id}
                gate={gate}
                isListed={listed.has(gate.id)}
                nowMs={Math.max(query.dataUpdatedAt, query.errorUpdatedAt)}
                runTo={(runId) => appendProjectToPath(`/engine/runs?run=${runId}`, projectId)}
              />
            ))}
          </ul>
        </div>
      )}
    </>
  );
}
