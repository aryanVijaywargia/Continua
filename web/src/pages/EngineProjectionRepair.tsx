import { useEffect, useState, type ChangeEvent, type FormEvent, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { AlertTriangle, X } from 'lucide-react';
import {
  ApiError,
  backfillEngineProjections,
  isAuthError,
  type EngineProjectionBackfillAction,
  type EngineProjectionBackfillRequest,
  type EngineProjectionBackfillResponse,
  type EngineProjectionState,
  type EngineRunStatus,
} from '../api/client';
import { AuthErrorBanner } from '../components/AuthErrorBanner';
import { Btn } from '../components/DebuggerKit';
import { buildProjectPath } from '../utils/projectSearchParams';

/** The section id; `/tools/engine-health#projection-repair` scrolls to it. */
export const PROJECTION_REPAIR_ID = 'projection-repair';

const RUN_STATUSES: EngineRunStatus[] = [
  'QUEUED',
  'RUNNING',
  'WAITING',
  'SUSPENDED',
  'QUARANTINED',
  'COMPLETED',
  'FAILED',
  'CANCELLED',
  'TERMINATED',
  'CONTINUED_AS_NEW',
];

const PROJECTION_STATES: EngineProjectionState[] = [
  'summary_only',
  'up_to_date',
  'catching_up',
  'journal_expired',
];

const ACTION_LABELS: Record<EngineProjectionBackfillAction, string> = {
  would_repair: 'Would repair',
  repair_requested: 'Repair requested',
  skipped: 'Skipped',
};

const FIELD_CLASS =
  'h-8 w-full min-w-0 rounded-[3px] border border-line-strong bg-panel px-2 font-mono text-[13px] text-fg outline-none focus-visible:border-accent disabled:opacity-60';
const LIMIT_ERROR_ID = 'projection-repair-limit-error';

type FormState = {
  engine_instance_key: string;
  engine_definition_name: string;
  engine_run_status: '' | EngineRunStatus;
  engine_projection_state: EngineProjectionState;
  older_than: string;
  limit: string;
};

type RequestMode = 'idle' | 'dry-run' | 'apply';

function defaultFormState(): FormState {
  return {
    engine_instance_key: '',
    engine_definition_name: '',
    engine_run_status: '',
    engine_projection_state: 'summary_only',
    older_than: '',
    limit: '50',
  };
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Unknown error';
}

function localDateTimeToUTC(value: string): string | undefined {
  if (!value.trim()) {
    return undefined;
  }
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) {
    return undefined;
  }
  return parsed.toISOString();
}

function buildRequest(form: FormState, dryRun: boolean): EngineProjectionBackfillRequest {
  return {
    dry_run: dryRun,
    limit: Number(form.limit || '50'),
    ...(form.older_than ? { older_than: localDateTimeToUTC(form.older_than) } : {}),
    ...(form.engine_instance_key.trim()
      ? { engine_instance_key: form.engine_instance_key.trim() }
      : {}),
    ...(form.engine_definition_name.trim()
      ? { engine_definition_name: form.engine_definition_name.trim() }
      : {}),
    ...(form.engine_run_status ? { engine_run_status: form.engine_run_status } : {}),
    engine_projection_state: form.engine_projection_state,
  };
}

function classifyBackfillError(error: unknown): { title: string; message: string; auth: boolean } {
  if (isAuthError(error)) {
    return {
      auth: true,
      title: 'Authentication required',
      message: errorMessage(error),
    };
  }
  if (error instanceof ApiError) {
    if (error.status === 400) {
      return {
        auth: false,
        title: 'Request needs correction',
        message: error.message,
      };
    }
    if (error.status === 404) {
      return {
        auth: false,
        title: 'Engine API disabled',
        message: 'The projection repair endpoint is not available on this server.',
      };
    }
    if (error.status >= 500) {
      return {
        auth: false,
        title: 'Backend failure',
        message: error.message,
      };
    }
  }
  return {
    auth: false,
    title: 'Backend failure',
    message: errorMessage(error),
  };
}

function plural(count: number, noun: string): string {
  return `${count} ${noun}${count === 1 ? '' : 's'}`;
}

function repairLabel(count: number | null): string {
  return count ? `Repair ${plural(count, 'projection')}` : 'Repair projections';
}

function describeResult(result: EngineProjectionBackfillResponse): string {
  if (result.dry_run) {
    return result.eligible_count === 0
      ? 'The dry run completed successfully. It found no repair targets.'
      : `The dry run completed successfully. It found ${plural(result.eligible_count, 'repair target')}.`;
  }
  const skipped = result.skipped_count > 0 ? ` It skipped ${result.skipped_count}.` : '';
  return `The repair completed. It requested repair for ${plural(result.repair_requested_count, 'run')}.${skipped}`;
}

/**
 * Projection repair, a section of the Engine health page: filter the runs, run
 * a dry run, then confirm the repair of the runs that dry run found.
 */
export function EngineProjectionRepair({ projectId }: { projectId?: string }) {
  const [form, setForm] = useState<FormState>(defaultFormState);
  const [result, setResult] = useState<EngineProjectionBackfillResponse | null>(null);
  const [lastEligibleCount, setLastEligibleCount] = useState<number | null>(null);
  const [hasDryRun, setHasDryRun] = useState(false);
  const [stale, setStale] = useState(false);
  const [requestMode, setRequestMode] = useState<RequestMode>('idle');
  const [limitError, setLimitError] = useState<string | null>(null);
  const [requestError, setRequestError] = useState<ReturnType<typeof classifyBackfillError> | null>(null);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const isApplying = requestMode === 'apply';
  const isDryRunning = requestMode === 'dry-run';
  const applyDisabled =
    isApplying ||
    isDryRunning ||
    stale ||
    lastEligibleCount === null ||
    lastEligibleCount === 0;
  const applyDisabledCopy = stale
    ? 'Run a fresh dry run to repair.'
    : lastEligibleCount === 0
      ? 'No eligible runs to repair.'
      : null;

  const updateField = (field: keyof FormState) => (
    event: ChangeEvent<HTMLInputElement | HTMLSelectElement>
  ) => {
    setForm((current) => ({ ...current, [field]: event.target.value }));
    setRequestError(null);
    // A changed filter voids the dry run, so an open confirmation must not repair with it.
    setConfirmOpen(false);
    if (result || hasDryRun) {
      setResult(null);
      setStale(true);
    }
    if (field === 'limit') {
      const value = Number(event.target.value);
      setLimitError(value > 100 ? 'Limit must be 100 or less.' : null);
    }
  };

  const runBackfill = async (dryRun: boolean) => {
    if (requestMode !== 'idle') {
      return;
    }
    const limit = Number(form.limit || '50');
    if (limit > 100) {
      setLimitError('Limit must be 100 or less.');
      return;
    }
    setLimitError(null);
    setRequestError(null);
    setRequestMode(dryRun ? 'dry-run' : 'apply');
    try {
      const response = await backfillEngineProjections(buildRequest(form, dryRun));
      setResult(response);
      if (dryRun) {
        setHasDryRun(true);
      }
      setStale(false);
      setLastEligibleCount(response.eligible_count);
    } catch (error) {
      setRequestError(classifyBackfillError(error));
    } finally {
      setRequestMode('idle');
      setConfirmOpen(false);
    }
  };

  const handleDryRun = (event: FormEvent) => {
    event.preventDefault();
    void runBackfill(true);
  };

  return (
    <section
      id={PROJECTION_REPAIR_ID}
      aria-labelledby={`${PROJECTION_REPAIR_ID}-title`}
      className="flex min-w-0 scroll-mt-14 flex-col gap-3.5 border-t border-line-strong bg-panel px-5 pb-6 pt-[18px] xl:border-l xl:border-t-0"
    >
      <div className="flex flex-col gap-1">
        <h2 id={`${PROJECTION_REPAIR_ID}-title`} className="m-0 text-[15px] font-semibold text-fg">
          Projection repair
        </h2>
        <p className="m-0 text-xs text-fg-2">Preview and repair stale engine trace projections.</p>
      </div>

      <form className="flex flex-col gap-3.5" onSubmit={handleDryRun}>
        <fieldset
          disabled={requestMode !== 'idle'}
          className="m-0 grid min-w-0 grid-cols-[repeat(auto-fit,minmax(min(150px,100%),1fr))] gap-3 p-0"
        >
          <RepairField label="Projection state">
            <select
              className={FIELD_CLASS}
              value={form.engine_projection_state}
              onChange={updateField('engine_projection_state')}
            >
              {PROJECTION_STATES.map((state) => (
                <option key={state} value={state}>
                  {state}
                </option>
              ))}
            </select>
          </RepairField>
          <RepairField label="Run status">
            <select
              className={FIELD_CLASS}
              value={form.engine_run_status}
              onChange={updateField('engine_run_status')}
            >
              <option value="">Any status</option>
              {RUN_STATUSES.map((status) => (
                <option key={status} value={status}>
                  {status}
                </option>
              ))}
            </select>
          </RepairField>
          <RepairField label="Definition name">
            <input
              className={FIELD_CLASS}
              value={form.engine_definition_name}
              onChange={updateField('engine_definition_name')}
            />
          </RepairField>
          <RepairField label="Instance key">
            <input
              className={FIELD_CLASS}
              value={form.engine_instance_key}
              onChange={updateField('engine_instance_key')}
            />
          </RepairField>
          <RepairField label="Older than">
            <input
              className={FIELD_CLASS}
              type="datetime-local"
              value={form.older_than}
              onChange={updateField('older_than')}
            />
          </RepairField>
          <RepairField label="Limit">
            <input
              aria-describedby={limitError ? LIMIT_ERROR_ID : undefined}
              aria-invalid={limitError ? true : undefined}
              className={FIELD_CLASS}
              min="1"
              max="100"
              step="1"
              type="number"
              value={form.limit}
              onChange={updateField('limit')}
            />
          </RepairField>
        </fieldset>

        {limitError ? (
          <p id={LIMIT_ERROR_ID} className="m-0 text-xs font-medium text-err">
            {limitError}
          </p>
        ) : null}
        <p className="m-0 text-xs text-fg-3">
          Times entered are converted to UTC before submission. Default repair target is
          summary_only; the other states return zero eligible rows. At most 100 runs per request.
        </p>

        {result ? (
          <BackfillResult projectId={projectId} result={result} />
        ) : (
          <p className="m-0 border-y border-line py-3 text-xs text-fg-3">
            Run a dry run to preview eligible projection repairs.
          </p>
        )}

        <div className="flex flex-wrap items-center gap-2">
          <Btn kind="primary" type="submit" disabled={isDryRunning || isApplying}>
            {isDryRunning ? 'Running…' : hasDryRun && !stale ? 'Run dry run again' : 'Run dry run'}
          </Btn>
          {hasDryRun ? (
            <Btn
              kind="secondary"
              type="button"
              disabled={applyDisabled}
              onClick={() => setConfirmOpen(true)}
            >
              {isApplying ? 'Repairing…' : repairLabel(stale ? null : lastEligibleCount)}
            </Btn>
          ) : null}
          {applyDisabledCopy ? <span className="text-xs text-fg-3">{applyDisabledCopy}</span> : null}
        </div>
      </form>

      {requestError ? (
        requestError.auth ? (
          <AuthErrorBanner message={requestError.message} />
        ) : (
          <div
            role="alert"
            className="rounded-[3px] border border-err-line bg-err-bg px-3 py-2.5 text-xs text-err"
          >
            <span className="font-semibold">{requestError.title}</span>: {requestError.message}
            <button
              type="button"
              className="ml-2 font-semibold underline underline-offset-2"
              onClick={() => void runBackfill(true)}
            >
              Retry dry run
            </button>
          </div>
        )
      ) : null}

      {confirmOpen && lastEligibleCount !== null ? (
        <RepairConfirmation
          count={lastEligibleCount}
          isApplying={isApplying}
          onCancel={() => setConfirmOpen(false)}
          onConfirm={() => void runBackfill(false)}
        />
      ) : null}
    </section>
  );
}

function RepairField({ children, label }: { children: ReactNode; label: string }) {
  return (
    <label className="flex min-w-0 flex-col gap-1 text-xs text-fg-2">
      {label}
      {children}
    </label>
  );
}

function BackfillResult({
  projectId,
  result,
}: {
  projectId?: string;
  result: EngineProjectionBackfillResponse;
}) {
  return (
    <>
      <dl className="m-0 grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] border-y border-line-strong border-t-[1.5px] border-t-fg font-mono text-xs">
        <ResultCount label="Eligible" value={result.eligible_count} />
        <ResultCount label="Skipped" value={result.skipped_count} />
        <ResultCount label="Repair requested" value={result.repair_requested_count} />
      </dl>
      <p className="m-0 text-xs text-fg-2">{describeResult(result)}</p>
      {result.results.length > 0 ? (
        <ul
          aria-label={result.dry_run ? 'Repair targets' : 'Repaired runs'}
          className="m-0 list-none border-t border-line p-0"
        >
          {result.results.map((row) => (
            <li key={row.run_id} className="flex flex-col gap-0.5 border-b border-line py-2 text-xs">
              <div className="flex min-w-0 items-center gap-2">
                <Link
                  className="min-w-0 flex-1 truncate font-mono text-accent hover:underline"
                  title={row.trace_id}
                  to={buildProjectPath(`/traces/${row.trace_id}`, projectId)}
                >
                  {row.trace_id}
                </Link>
                <span className="shrink-0 text-fg-2">{ACTION_LABELS[row.action]}</span>
              </div>
              <div className="flex min-w-0 flex-wrap gap-x-2 font-mono text-[11px] text-fg-3">
                <span className="min-w-0 truncate" title={row.run_id}>
                  {row.run_id}
                </span>
                <span>{row.projection_state}</span>
                {row.reason ? <span>{row.reason}</span> : null}
              </div>
            </li>
          ))}
        </ul>
      ) : null}
    </>
  );
}

function ResultCount({ label, value }: { label: string; value: number }) {
  return (
    <div className="py-2.5 pr-2">
      <dt className="text-fg-3">{label}</dt>
      <dd className="m-0 text-xl tabular-nums text-fg">{value}</dd>
    </div>
  );
}

function RepairConfirmation({
  count,
  isApplying,
  onCancel,
  onConfirm,
}: {
  count: number;
  isApplying: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  useEffect(() => {
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !isApplying) {
        onCancel();
      }
    };
    window.addEventListener('keydown', closeOnEscape);
    return () => window.removeEventListener('keydown', closeOnEscape);
  }, [isApplying, onCancel]);

  return (
    <div className="fixed inset-0 z-[90] flex items-center justify-center bg-black/40 p-4">
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="projection-repair-confirm-title"
        className="w-full max-w-md rounded-[3px] border border-line-strong bg-panel text-fg shadow-2xl"
      >
        <div className="flex items-start gap-3 border-b border-line px-5 py-4">
          <AlertTriangle aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-err" />
          <div className="min-w-0 flex-1">
            <h2 id="projection-repair-confirm-title" className="m-0 text-[15px] font-semibold">
              Repair projections
            </h2>
            <p className="mt-1.5 text-[13px] text-fg-2">
              Last dry run found {plural(count, 'eligible run')}. Backend state may have changed
              since the dry run.
            </p>
          </div>
          <button
            type="button"
            aria-label="Close confirmation"
            disabled={isApplying}
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg"
            onClick={onCancel}
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </div>
        <div className="flex justify-end gap-2 px-5 py-3.5">
          <Btn autoFocus kind="secondary" type="button" disabled={isApplying} onClick={onCancel}>
            Cancel
          </Btn>
          <button
            type="button"
            disabled={isApplying}
            className="inline-flex h-8 items-center justify-center rounded-md border border-err-line bg-err-bg px-3 text-[13px] font-semibold text-err disabled:cursor-not-allowed disabled:opacity-50"
            onClick={onConfirm}
          >
            {isApplying ? 'Repairing…' : repairLabel(count)}
          </button>
        </div>
      </div>
    </div>
  );
}
