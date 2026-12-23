import { Link } from 'react-router-dom';
import { Zap } from 'lucide-react';
import { type Trace } from '../../api/client';
import { Chip, DataTable, Td, Th, Tr } from '../../components/DebuggerKit';
import { PaginationControls } from '../../components/PaginationControls';
import { TraceName } from '../../components/ui/TraceName';
import { DateTime } from '../../components/ui/DateTime';
import { StatusPill } from '../../components/ui/StatusPill';
import { UnavailableDuration } from '../../components/ui/UnavailableDuration';
import {
  formatCost,
  formatDerivedDuration,
  formatTokens,
  getTraceTiming,
  shownTraceStatus,
  shortId,
} from '../../utils/format';
import { DEFAULT_PAGE_SIZE } from '../../utils/pagination';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import { isTerminalTraceStatus } from '../sessionCompareUtils';
import { CompareRoleButton } from './SessionCompareBar';
import { isUsageUnverified } from './sessionDisplay';
import type {
  CompareRole,
  HistoryMode,
  SessionDetailCompareState,
  SessionTraceTableState,
} from './useSessionDetailSearchParams';

/** The Timeline view: every trace of the session as a paged, sortable table. */
export function SessionTracesTable({
  assignCompareRole,
  compare,
  error,
  filters,
  isPending,
  returnTo,
  setFilters,
  total,
  traces,
}: {
  assignCompareRole: (role: CompareRole, traceId: string, mode?: HistoryMode) => void;
  compare: SessionDetailCompareState;
  error: unknown;
  filters: SessionTraceTableState;
  isPending: boolean;
  returnTo: string;
  setFilters: (updates: Partial<SessionTraceTableState>, mode?: HistoryMode) => void;
  total: number;
  traces: Trace[];
}) {
  const errorBanner = error ? (
    <div className="mx-5 mb-3 rounded-[3px] border border-err-line bg-err-bg px-3 py-2 text-sm text-err">
      Error loading traces: {error instanceof Error ? error.message : 'Unknown error'}
    </div>
  ) : null;

  if (isPending) {
    return (
      <>
        {errorBanner}
        <div className="app-empty-state">Loading traces...</div>
      </>
    );
  }

  if (traces.length === 0) {
    return (
      <>
        {errorBanner}
        <div className="app-empty-state">
          <h3 className="text-base font-semibold text-fg">
            {filters.status ? 'No traces match this filter' : 'No traces in this session'}
          </h3>
          <p className="mt-2">
            {filters.status
              ? 'Choose All to see every trace.'
              : 'Traces will appear here as they are ingested.'}
          </p>
        </div>
      </>
    );
  }

  return (
    <>
      {errorBanner}
      <DataTable className="min-w-0 [&>table]:min-w-[880px]">
        <colgroup>
          <col className="w-[104px]" />
          <col className="w-[34%]" />
          <col className="w-[92px]" />
          <col className="w-[84px]" />
          <col className="w-[80px]" />
          <col className="w-[64px]" />
          <col className="w-[150px]" />
          <col className="w-[120px]" />
        </colgroup>
        <thead>
          <tr>
            <Th className="pl-5 font-medium">Status</Th>
            <Th className="font-medium">Trace</Th>
            <Th align="right" className="font-medium">
              Duration
            </Th>
            <Th align="right" className="font-medium">
              Tokens
            </Th>
            <Th align="right" className="font-medium">
              Cost
            </Th>
            <Th align="right" className="font-medium">
              Errors
            </Th>
            <Th
              align="right"
              className="font-medium"
              sortable
              sortActive={filters.sort_by === 'started_at'}
              sortDir={filters.sort_dir}
              onSort={() =>
                setFilters({
                  sort_by: 'started_at',
                  sort_dir:
                    filters.sort_by === 'started_at' && filters.sort_dir === 'asc' ? 'desc' : 'asc',
                })
              }
            >
              Started
            </Th>
            <Th align="right" className="pr-5 font-medium">
              Compare
            </Th>
          </tr>
        </thead>
        <tbody>
          {traces.map((trace) => (
            <SessionTraceRow
              assignCompareRole={assignCompareRole}
              compare={compare}
              key={trace.id}
              projectId={filters.project_id}
              returnTo={returnTo}
              trace={trace}
            />
          ))}
        </tbody>
      </DataTable>
      <div className="border-t border-line px-5 py-2">
        <PaginationControls
          offset={filters.offset}
          pageSize={filters.limit ?? DEFAULT_PAGE_SIZE}
          total={total}
          currentItemCount={traces.length}
          onOffsetChange={(offset) => setFilters({ offset })}
          onPageSizeChange={(limit) => setFilters({ limit })}
          onRepairOffset={(offset) => setFilters({ offset }, 'replace')}
        />
      </div>
      <p className="px-5 pb-4 text-xs text-fg-3">
        Tokens and cost show “—” where a trace reports 0 or nothing; the source cannot prove those
        are measured zeros.
      </p>
    </>
  );
}

function SessionTraceRow({
  compare,
  assignCompareRole,
  projectId,
  trace,
  returnTo,
}: {
  compare: SessionDetailCompareState;
  assignCompareRole: (role: CompareRole, traceId: string, mode?: HistoryMode) => void;
  projectId?: string;
  trace: Trace;
  returnTo: string;
}) {
  const duration = getTraceTiming(trace).durationMs;
  const usageVerified = !isUsageUnverified([
    trace.total_tokens_in,
    trace.total_tokens_out,
    trace.total_cost_usd,
  ]);
  const isSelectable = isTerminalTraceStatus(trace.status);
  const errorCount = trace.error_count ?? 0;

  return (
    <Tr className="hover:bg-hover">
      <Td className="pl-5 text-xs">
        <StatusPill label={trace.status === 'COMPLETED' ? 'OK' : undefined} status={shownTraceStatus(trace)} />
      </Td>
      <Td>
        <div className="flex min-w-0 flex-col gap-0.5">
          <Link
            to={appendProjectToPath(`/traces/${trace.id}`, projectId)}
            state={{ returnTo }}
            className="truncate font-mono text-xs text-fg hover:underline"
          >
            <TraceName name={trace.name} />
          </Link>
          <div className="flex min-w-0 items-center gap-1.5">
            <span className="truncate font-mono text-[11px] text-fg-3" title={trace.id}>
              {shortId(trace.id)}
            </span>
            {trace.engine ? <Chip icon={Zap}>{trace.engine.definition_name}</Chip> : null}
          </div>
        </div>
      </Td>
      <Td align="right" mono className="text-xs">
        {duration == null ? (
          <UnavailableDuration className="whitespace-nowrap" />
        ) : (
          formatDerivedDuration(duration)
        )}
      </Td>
      <Td align="right" mono dim className="text-xs">
        {usageVerified
          ? formatTokens((trace.total_tokens_in ?? 0) + (trace.total_tokens_out ?? 0))
          : '—'}
      </Td>
      <Td align="right" mono dim className="text-xs">
        {usageVerified ? formatCost(trace.total_cost_usd) : '—'}
      </Td>
      <Td align="right" mono className={`text-xs ${errorCount > 0 ? '!text-err' : ''}`}>
        {errorCount}
      </Td>
      <Td align="right" dim className="font-mono text-xs">
        <DateTime value={trace.started_at} />
      </Td>
      <Td className="pr-5">
        <div className="flex justify-end gap-1">
          <CompareRoleButton
            disabled={!isSelectable}
            isSelected={compare.baseline_trace_id === trace.id}
            label="Base"
            onClick={() => assignCompareRole('baseline', trace.id)}
            title={!isSelectable ? 'Trace must complete before it can be compared' : undefined}
          />
          <CompareRoleButton
            disabled={!isSelectable}
            isSelected={compare.candidate_trace_id === trace.id}
            label="Cand"
            onClick={() => assignCompareRole('candidate', trace.id)}
            title={!isSelectable ? 'Trace must complete before it can be compared' : undefined}
          />
        </div>
      </Td>
    </Tr>
  );
}
