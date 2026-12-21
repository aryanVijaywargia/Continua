import { useId, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import {
  ApiError,
  cancelEngineRun,
  purgeEngineRun,
  repairEngineRun,
  resumeEngineRun,
  signalEngineRun,
  suspendEngineRun,
  terminateEngineRun,
  type EnginePurgeMode,
  type EngineRepairReason,
  type EngineRunStatus,
  type EngineRunSummary,
  type JsonValue,
} from '../api/client';
import { Dialog } from '../components/ui/Dialog';

type EngineAction =
  | 'signal'
  | 'cancel'
  | 'suspend'
  | 'resume'
  | 'terminate'
  | 'purge'
  | 'repair';

type FeedbackTone = 'success' | 'info' | 'warning' | 'error';

interface FeedbackState {
  tone: FeedbackTone;
  title: string;
  message: string;
}

type ConfirmableAction = 'cancel' | 'terminate' | 'purge';

export interface EngineRunControlsApi {
  busy: boolean;
  pendingAction: EngineAction | null;
  enabled: Record<EngineAction, boolean>;
  openSignal: () => void;
  confirm: (action: ConfirmableAction) => void;
  suspend: () => void;
  resume: () => void;
  repair: () => void;
}

interface EngineControlBarProps {
  engine: EngineRunSummary;
  traceId: string;
}

const NON_TERMINAL_ENGINE_STATUSES: ReadonlySet<EngineRunStatus> = new Set([
  'QUEUED',
  'RUNNING',
  'WAITING',
  'SUSPENDED',
  'QUARANTINED',
]);

const PURGEABLE_ENGINE_STATUSES: ReadonlySet<EngineRunStatus> = new Set([
  'COMPLETED',
  'FAILED',
  'CANCELLED',
  'TERMINATED',
  'CONTINUED_AS_NEW',
]);

const ACTION_LABELS: Record<EngineAction, string> = {
  signal: 'Signal',
  cancel: 'Cancel',
  suspend: 'Suspend',
  resume: 'Resume',
  terminate: 'Terminate',
  purge: 'Purge',
  repair: 'Repair',
};

/** Every engine action for the run, laid out for the trace detail page. */
export function EngineControlBar({
  engine,
  traceId,
}: EngineControlBarProps) {
  return (
    <section className="rounded-[3px] border border-line bg-panel p-4 sm:p-5">
      <EngineRunControls runId={engine.run_id} status={engine.status} traceId={traceId}>
        {(controls) => (
          <div className="flex flex-col gap-4 xl:flex-row xl:items-start xl:justify-between">
            <div>
              <div className="text-[11px] font-medium uppercase tracking-[0.06em] text-fg-3">
                Engine controls
              </div>
              <h2 className="mt-1.5 font-condensed text-lg font-semibold text-fg">
                Drive the engine run from the debugger
              </h2>
              <p className="mt-1.5 text-sm leading-6 text-fg-2">
                Send signals, request state transitions, repair projections, or
                purge retained engine data from the current trace.
              </p>
            </div>

            <div className="flex flex-wrap gap-2 xl:justify-end">
              <ActionButton action="signal" controls={controls} onClick={controls.openSignal} />
              <ActionButton
                action="cancel"
                controls={controls}
                onClick={() => controls.confirm('cancel')}
              />
              <ActionButton action="suspend" controls={controls} onClick={controls.suspend} />
              <ActionButton action="resume" controls={controls} onClick={controls.resume} />
              <ActionButton
                action="terminate"
                controls={controls}
                onClick={() => controls.confirm('terminate')}
              />
              <ActionButton
                action="purge"
                controls={controls}
                onClick={() => controls.confirm('purge')}
              />
              <ActionButton action="repair" controls={controls} onClick={controls.repair} />
            </div>
          </div>
        )}
      </EngineRunControls>
    </section>
  );
}

/**
 * The engine run actions with their dialogs and result feedback.
 * `children` lays out the buttons; the busy line, feedback, and dialogs
 * render after them.
 */
export function EngineRunControls({
  children,
  runId,
  status,
  traceId,
}: {
  children: (controls: EngineRunControlsApi) => ReactNode;
  runId: string;
  status: EngineRunStatus;
  traceId: string;
}) {
  const queryClient = useQueryClient();
  const actionsRef = useRef<HTMLDivElement>(null);
  const [pendingAction, setPendingAction] = useState<EngineAction | null>(null);
  const [feedback, setFeedback] = useState<FeedbackState | null>(null);
  const [isSignalModalOpen, setIsSignalModalOpen] = useState(false);
  const [signalName, setSignalName] = useState('');
  const [signalPayload, setSignalPayload] = useState('');
  const [confirmAction, setConfirmAction] = useState<ConfirmableAction | null>(null);
  const [purgeMode, setPurgeMode] =
    useState<EnginePurgeMode>('projection_only');

  const signalNameTrimmed = signalName.trim();
  const signalPayloadTrimmed = signalPayload.trim();
  const parsedSignalPayload = useMemo(() => {
    if (!signalPayloadTrimmed) {
      return { value: undefined as JsonValue | undefined, error: null };
    }

    try {
      return {
        value: JSON.parse(signalPayloadTrimmed) as JsonValue,
        error: null,
      };
    } catch {
      return {
        value: undefined,
        error: 'Payload must be valid JSON.',
      };
    }
  }, [signalPayloadTrimmed]);

  const isBusy = pendingAction !== null;
  const nonTerminal = NON_TERMINAL_ENGINE_STATUSES.has(status);
  const enabled: Record<EngineAction, boolean> = {
    signal: nonTerminal,
    cancel: nonTerminal,
    suspend: status === 'QUEUED' || status === 'RUNNING' || status === 'WAITING',
    resume: status === 'SUSPENDED' || status === 'QUARANTINED',
    terminate: nonTerminal,
    purge: PURGEABLE_ENGINE_STATUSES.has(status),
    repair: true,
  };
  const signalSubmitDisabled =
    isBusy || !signalNameTrimmed || parsedSignalPayload.error !== null;

  async function invalidateEngineQueries() {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['trace', traceId] }),
      queryClient.invalidateQueries({ queryKey: ['timeline', traceId] }),
      queryClient.invalidateQueries({ queryKey: ['spans', traceId] }),
      queryClient.invalidateQueries({
        queryKey: ['enginePendingWork', runId],
      }),
      queryClient.invalidateQueries({
        queryKey: ['engineRunHistory', runId],
      }),
      queryClient.invalidateQueries({ queryKey: ['traces'] }),
      queryClient.invalidateQueries({ queryKey: ['engine-runs'] }),
    ]);
  }

  async function refreshConflictState() {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['trace', traceId] }),
      queryClient.invalidateQueries({
        queryKey: ['enginePendingWork', runId],
      }),
    ]);
  }

  async function runAction(
    action: EngineAction,
    request: () => Promise<FeedbackState>
  ) {
    setPendingAction(action);

    try {
      const nextFeedback = await request();
      setFeedback(nextFeedback);
      await invalidateEngineQueries();
    } catch (error) {
      if (error instanceof ApiError && error.status === 409) {
        await refreshConflictState();
      }

      setFeedback({
        tone: 'error',
        title: `${ACTION_LABELS[action]} failed`,
        message: error instanceof Error ? error.message : 'Request failed.',
      });
    } finally {
      setPendingAction(null);
    }
  }

  async function handleSignalSubmit() {
    if (signalSubmitDisabled) {
      return;
    }

    await runAction('signal', async () => {
      const response = await signalEngineRun(runId, {
        signal_name: signalNameTrimmed,
        payload: parsedSignalPayload.value,
      });
      setIsSignalModalOpen(false);
      setSignalName('');
      setSignalPayload('');

      return response.accepted
        ? {
            tone: 'success',
            title: 'Signal accepted',
            message: response.wake_applied
              ? 'The signal was delivered and the engine run was woken.'
              : 'The signal was delivered to the engine run.',
          }
        : {
            tone: 'info',
            title: 'Signal recorded',
            message: 'The signal request completed without waking the run.',
          };
    });
  }

  async function handleConfirmedAction() {
    if (!confirmAction) {
      return;
    }

    if (confirmAction === 'cancel') {
      await runAction('cancel', async () => {
        const response = await cancelEngineRun(runId);
        setConfirmAction(null);

        return response.accepted
          ? {
              tone: 'success',
              title: 'Cancel requested',
              message: response.wake_applied
                ? 'Cancel was requested and the engine run was woken.'
                : 'Cancel was requested for the engine run.',
            }
          : {
              tone: 'info',
              title: 'Cancel already satisfied',
              message: 'The engine run was already in a state that did not change.',
            };
      });
      return;
    }

    if (confirmAction === 'terminate') {
      await runAction('terminate', async () => {
        await terminateEngineRun(runId);
        setConfirmAction(null);

        return {
          tone: 'success',
          title: 'Run terminated',
          message: 'The engine run was terminated.',
        };
      });
      return;
    }

    await runAction('purge', async () => {
      const response = await purgeEngineRun(runId, purgeMode);
      setConfirmAction(null);
      setPurgeMode('projection_only');

      return response.deleted
        ? {
            tone: 'success',
            title: 'Purge applied',
            message:
              purgeMode === 'full'
                ? 'Projection state and retained engine history were purged.'
                : 'Projection state was purged for this engine run.',
          }
        : {
            tone: 'info',
            title: 'Purge already satisfied',
            message:
              purgeMode === 'full'
                ? 'Retained history was already removed for this engine run.'
                : 'Projection state was already absent for this engine run.',
          };
    });
  }

  async function handleRepair() {
    await runAction('repair', async () => {
      const response = await repairEngineRun(runId);
      return repairFeedbackForReason(response.reason);
    });
  }

  async function handleSuspend() {
    await runAction('suspend', async () => {
      await suspendEngineRun(runId);
      return {
        tone: 'success',
        title: 'Run suspended',
        message: 'The engine run is now suspended.',
      };
    });
  }

  async function handleResume() {
    await runAction('resume', async () => {
      await resumeEngineRun(runId);
      return {
        tone: 'success',
        title: 'Run resumed',
        message: 'The engine run resumed execution.',
      };
    });
  }

  return (
    <>
      <div
        ref={actionsRef}
        role="group"
        aria-label="Engine run actions"
        tabIndex={-1}
        className="outline-none"
      >
        {children({
          busy: isBusy,
          pendingAction,
          enabled,
          openSignal: () => setIsSignalModalOpen(true),
          confirm: setConfirmAction,
          suspend: () => void handleSuspend(),
          resume: () => void handleResume(),
          repair: () => void handleRepair(),
        })}
      </div>

      {isBusy ? (
        <div className="mt-3 rounded-[3px] border border-line bg-code px-3 py-2 text-xs text-fg-2">
          Submitting {pendingAction ? ACTION_LABELS[pendingAction].toLowerCase() : 'request'}...
        </div>
      ) : null}

      {feedback ? (
        <EngineControlFeedback feedback={feedback} />
      ) : null}

      {isSignalModalOpen ? (
        <ModalShell
          title="Send signal"
          returnFocusRef={actionsRef}
          description="Signal names are required. Payload is optional JSON."
          onClose={() => {
            if (!isBusy) {
              setIsSignalModalOpen(false);
            }
          }}
        >
          <div className="space-y-4">
            <div>
              <label
                htmlFor="engine-signal-name"
                className="mb-1 block text-sm font-medium text-fg-2"
              >
                Signal name
              </label>
              <input
                id="engine-signal-name"
                autoFocus
                type="text"
                value={signalName}
                onChange={(event) => setSignalName(event.target.value)}
                placeholder="e.g. approval_received"
                className="app-input"
              />
              {!signalNameTrimmed ? (
                <p className="mt-1 text-xs text-err">
                  Signal name is required.
                </p>
              ) : null}
            </div>

            <div>
              <label
                htmlFor="engine-signal-payload"
                className="mb-1 block text-sm font-medium text-fg-2"
              >
                Payload (JSON)
              </label>
              <textarea
                id="engine-signal-payload"
                rows={6}
                value={signalPayload}
                onChange={(event) => setSignalPayload(event.target.value)}
                placeholder='{"approved": true}'
                className="app-input resize-y font-mono"
              />
              {parsedSignalPayload.error ? (
                <p className="mt-1 text-xs text-err">
                  {parsedSignalPayload.error}
                </p>
              ) : (
                <p className="mt-1 text-xs text-fg-3">
                  Leave blank to send the signal without a payload.
                </p>
              )}
            </div>

            <div className="flex flex-wrap justify-end gap-2">
              <button
                type="button"
                onClick={() => setIsSignalModalOpen(false)}
                disabled={isBusy}
                className="app-button-secondary"
              >
                Close
              </button>
              <button
                type="button"
                onClick={() => void handleSignalSubmit()}
                disabled={signalSubmitDisabled}
                className="app-button-primary disabled:cursor-not-allowed disabled:opacity-60"
              >
                {pendingAction === 'signal' ? 'Submitting...' : 'Send signal'}
              </button>
            </div>
          </div>
        </ModalShell>
      ) : null}

      {confirmAction ? (
        <ModalShell
          title={confirmDialogTitle(confirmAction)}
          description={confirmDialogDescription(confirmAction)}
          returnFocusRef={actionsRef}
          onClose={() => {
            if (!isBusy) {
              setConfirmAction(null);
              setPurgeMode('projection_only');
            }
          }}
        >
          <div className="space-y-4">
            {confirmAction === 'purge' ? (
              <fieldset>
                <legend className="text-sm font-medium text-fg-2">
                  Purge mode
                </legend>
                <div className="mt-3 space-y-3">
                  <label className="flex items-start gap-3 rounded-[3px] border border-line bg-code p-3">
                    <input
                      type="radio"
                      name="purge-mode"
                      value="projection_only"
                      checked={purgeMode === 'projection_only'}
                      onChange={() => setPurgeMode('projection_only')}
                      disabled={isBusy}
                    />
                    <span>
                      <span className="block text-sm font-semibold text-fg">
                        Projection only
                      </span>
                      <span className="mt-1 block text-sm text-fg-2">
                        Remove derived projection state and keep retained engine
                        history.
                      </span>
                    </span>
                  </label>
                  <label className="flex items-start gap-3 rounded-[3px] border border-warn-line bg-warn-bg p-3 text-warn">
                    <input
                      type="radio"
                      name="purge-mode"
                      value="full"
                      checked={purgeMode === 'full'}
                      onChange={() => setPurgeMode('full')}
                      disabled={isBusy}
                    />
                    <span>
                      <span className="block text-sm font-semibold">
                        Full purge
                      </span>
                      <span className="mt-1 block text-sm">
                        Permanently delete retained engine history. This cannot
                        be recovered.
                      </span>
                    </span>
                  </label>
                </div>
              </fieldset>
            ) : null}

            <div className="flex flex-wrap justify-end gap-2">
              <button
                autoFocus
                type="button"
                onClick={() => {
                  setConfirmAction(null);
                  setPurgeMode('projection_only');
                }}
                disabled={isBusy}
                className="app-button-secondary"
              >
                Close
              </button>
              <button
                type="button"
                onClick={() => void handleConfirmedAction()}
                disabled={isBusy}
                className="app-button-primary disabled:cursor-not-allowed disabled:opacity-60"
              >
                {confirmAction === pendingAction
                  ? 'Submitting...'
                  : confirmDialogConfirmLabel(confirmAction)}
              </button>
            </div>
          </div>
        </ModalShell>
      ) : null}
    </>
  );
}

function ActionButton({
  action,
  controls,
  onClick,
}: {
  action: EngineAction;
  controls: EngineRunControlsApi;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={!controls.enabled[action] || controls.busy}
      className="app-button-secondary disabled:cursor-not-allowed disabled:opacity-60"
    >
      {controls.pendingAction === action ? 'Submitting...' : ACTION_LABELS[action]}
    </button>
  );
}

const FEEDBACK_TONE_CLASSES: Record<FeedbackTone, string> = {
  success: 'border-line-strong text-ok',
  info: 'border-line-strong text-fg',
  warning: 'border-warn-line bg-warn-bg text-warn',
  error: 'border-err-line bg-err-bg text-err',
};

function EngineControlFeedback({
  feedback,
}: {
  feedback: FeedbackState;
}) {
  return (
    <div
      role={feedback.tone === 'error' ? 'alert' : 'status'}
      className={`mt-3 rounded-[3px] border px-3 py-2 text-sm ${FEEDBACK_TONE_CLASSES[feedback.tone]}`}
    >
      <p className="font-medium">{feedback.title}</p>
      <p className="mt-0.5 text-xs">{feedback.message}</p>
    </div>
  );
}

function ModalShell({
  title,
  description,
  onClose,
  returnFocusRef,
  children,
}: {
  title: string;
  description: string;
  onClose: () => void;
  returnFocusRef: RefObject<HTMLElement>;
  children: ReactNode;
}) {
  const descriptionId = useId();
  return (
    <Dialog
      closeOnBackdrop
      describedBy={descriptionId}
      label={title}
      overlayClassName="app-overlay-enter fixed inset-0 z-50 flex items-center justify-center bg-black/45 px-4"
      className="w-full max-w-xl rounded-[3px] border border-line-strong bg-panel p-5 shadow-xl"
      returnFocusRef={returnFocusRef}
      onClose={onClose}
    >
      <div className="mb-4">
        <div className="text-[11px] font-medium uppercase tracking-[0.06em] text-fg-3">
          Engine action
        </div>
        <h3 className="mt-1.5 font-condensed text-lg font-semibold text-fg">
          {title}
        </h3>
        <p id={descriptionId} className="mt-1.5 text-sm leading-6 text-fg-2">
          {description}
        </p>
      </div>

      {children}
    </Dialog>
  );
}

function repairFeedbackForReason(reason: EngineRepairReason): FeedbackState {
  switch (reason) {
    case 'repair_requested':
      return {
        tone: 'success',
        title: 'Repair requested',
        message: 'Projection repair was requested for this engine run.',
      };
    case 'already_catching_up':
      return {
        tone: 'info',
        title: 'Already catching up',
        message: 'Projection repair is already in progress for this engine run.',
      };
    case 'already_up_to_date':
      return {
        tone: 'info',
        title: 'Already up to date',
        message: 'Projection state is already current for this engine run.',
      };
    case 'no_events_to_project':
      return {
        tone: 'info',
        title: 'No events to project',
        message: 'There are no retained engine events left to project.',
      };
    case 'history_expired':
      return {
        tone: 'warning',
        title: 'History expired',
        message:
          'The event journal has expired, so projection repair is not possible.',
      };
  }
}

function confirmDialogTitle(action: ConfirmableAction): string {
  switch (action) {
    case 'cancel':
      return 'Cancel run';
    case 'terminate':
      return 'Terminate run';
    case 'purge':
      return 'Purge retained engine data';
  }
}

function confirmDialogDescription(action: ConfirmableAction): string {
  switch (action) {
    case 'cancel':
      return 'Confirm before requesting cancellation for this engine run.';
    case 'terminate':
      return 'Confirm before forcefully terminating this engine run.';
    case 'purge':
      return 'Choose how much retained engine state to purge before continuing.';
  }
}

function confirmDialogConfirmLabel(action: ConfirmableAction): string {
  switch (action) {
    case 'cancel':
      return 'Confirm cancel';
    case 'terminate':
      return 'Confirm terminate';
    case 'purge':
      return 'Confirm purge';
  }
}
