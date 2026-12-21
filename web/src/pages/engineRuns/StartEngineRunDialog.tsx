import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useState, type FormEvent, type ReactNode } from 'react';
import { X } from 'lucide-react';
import {
  ApiError,
  fetchEngineInstance,
  fetchTraces,
  listEngineDefinitions,
  startEngineRun,
  type EngineRunStatus,
  type JsonValue,
} from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { DateTime } from '../../components/ui/DateTime';
import { Dialog } from '../../components/ui/Dialog';
import { queryErrorMessage } from '../traceDetail/queryError';

function generateRequestKey(): string {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) {
    return crypto.randomUUID();
  }
  return `req-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

export function StartEngineRunDialog({
  definitionVersions,
  onClose,
  onSuccess,
  projectId,
}: {
  definitionVersions: Map<string, Set<string>>;
  onClose: () => void;
  onSuccess: (traceId: string) => void;
  projectId?: string;
}) {
  const queryClient = useQueryClient();
  const [instanceKey, setInstanceKey] = useState('');
  const [definitionName, setDefinitionName] = useState('');
  const [definitionVersion, setDefinitionVersion] = useState('');
  const [definitionMode, setDefinitionMode] = useState<'picker' | 'manual'>('picker');
  const [requestKey, setRequestKey] = useState(generateRequestKey);
  const [inputText, setInputText] = useState('');
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [definitionError, setDefinitionError] = useState(false);
  const [preflight, setPreflight] = useState<
    | { state: 'idle' }
    | { state: 'checking' }
    | { state: 'available' }
    | { state: 'exists'; definition?: string; status?: EngineRunStatus }
    | { state: 'unknown'; message: string }
  >({ state: 'idle' });
  const [submitting, setSubmitting] = useState(false);
  const definitionsQuery = useQuery({
    queryKey: ['engine-definitions', projectId ?? null],
    queryFn: listEngineDefinitions,
  });
  const definitions = definitionsQuery.data?.definitions ?? [];
  const definitionNames = Array.from(
    new Set(definitions.map((definition) => definition.definition_name))
  );
  const pickerVersions = definitions.filter(
    (definition) => definition.definition_name === definitionName
  );
  const versionSuggestions = definitionName
    ? Array.from(definitionVersions.get(definitionName) ?? [])
    : [];
  const definitionsLoading = definitionsQuery.isPending;
  const manualOnly =
    !definitionsLoading &&
    (definitionsQuery.isError || definitionsQuery.data?.definitions.length === 0);
  const manualMode = definitionMode === 'manual' || manualOnly;
  const staleDefinitions = definitions.filter((definition) => !definition.live);

  const runPreflight = async (): Promise<void> => {
    const key = instanceKey.trim();
    if (!key) {
      setPreflight({ state: 'idle' });
      return;
    }
    setPreflight({ state: 'checking' });
    try {
      const instance = await fetchEngineInstance(key);
      setPreflight({
        state: 'exists',
        definition: instance.current_run.definition_name,
        status: instance.current_run.status,
      });
    } catch (error) {
      if (error instanceof ApiError && error.status === 404) {
        setPreflight({ state: 'available' });
        return;
      }
      setPreflight({
        state: 'unknown',
        message: queryErrorMessage(error),
      });
    }
  };

  const handleDefinitionNameChange = (value: string) => {
    setDefinitionName(value);
    setDefinitionVersion('');
    setDefinitionError(false);
  };

  const parseInput = (): JsonValue | undefined => {
    const trimmed = inputText.trim();
    if (!trimmed) {
      return undefined;
    }
    const parsed = JSON.parse(trimmed) as JsonValue;
    return parsed;
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (submitting) {
      return;
    }
    setFieldError(null);
    setSubmitError(null);
    setDefinitionError(false);

    if (
      !manualMode &&
      !definitions.some(
        (definition) =>
          definition.live &&
          definition.definition_name === definitionName &&
          definition.definition_version === definitionVersion
      )
    ) {
      setFieldError('Select a live definition and version.');
      return;
    }

    let input: JsonValue | undefined;
    try {
      input = parseInput();
    } catch {
      setFieldError('Input must be valid JSON.');
      return;
    }

    if (!instanceKey.trim() || !definitionName.trim() || !definitionVersion.trim() || !requestKey.trim()) {
      setFieldError('Instance key, definition, version, and idempotency key are required.');
      return;
    }

    setSubmitting(true);
    try {
      await runPreflight();
      const response = await startEngineRun({
        instance_key: instanceKey.trim(),
        definition_name: definitionName.trim(),
        definition_version: definitionVersion.trim(),
        request_key: requestKey.trim(),
        ...(input !== undefined ? { input } : {}),
      });
      const projectedTraces = await fetchTraces({
        engine_only: true,
        engine_run_id: response.run_id,
        limit: 1,
        ...(projectId ? { project_id: projectId } : {}),
      });
      const projectedTrace = projectedTraces.traces.find(
        (trace) => trace.engine?.run_id === response.run_id
      );
      if (!projectedTrace) {
        throw new Error('Run started, but its projected trace could not be resolved.');
      }
      await queryClient.invalidateQueries({ queryKey: ['engine-runs', projectId ?? null] });
      onSuccess(projectedTrace.id);
    } catch (error) {
      if (error instanceof ApiError && error.status === 409 && error.code === 'instance_conflict') {
        setSubmitError('Instance conflict. Recheck the durable workflow identity and run preflight again.');
      } else if (error instanceof ApiError && error.code === 'definition_not_registered') {
        setDefinitionError(true);
        setSubmitError('Definition is not registered. Check the engine definition configuration before retrying.');
      } else {
        setSubmitError(queryErrorMessage(error));
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      label="Start run"
      overlayClassName="fixed inset-0 z-[90] flex items-center justify-center bg-black/45 p-4"
      className="max-h-[92vh] w-full max-w-2xl overflow-y-auto rounded-[3px] border border-line-strong bg-panel shadow-xl"
      onClose={onClose}
    >
      <form onSubmit={(event) => void handleSubmit(event)}>
        <div className="flex items-center justify-between border-b border-line px-5 py-4">
          <div>
            <h2 className="font-condensed text-lg font-semibold text-fg">Start run</h2>
            <p className="mt-1 text-sm text-fg-2">
              Launch an engine workflow and open its projected trace.
            </p>
          </div>
          <button
            type="button"
            aria-label="Close Start run"
            className="inline-flex h-8 w-8 items-center justify-center rounded-[3px] border border-line-strong text-fg-2 hover:text-fg"
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="grid gap-4 px-5 py-4">
          <FormField label="Instance key" helper="The durable workflow identity, not a run id.">
            <div className="flex gap-2">
              <input
                autoFocus
                className="app-input h-9 flex-1 rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 text-sm"
                value={instanceKey}
                onBlur={() => void runPreflight()}
                onChange={(event) => {
                  setInstanceKey(event.target.value);
                  setPreflight({ state: 'idle' });
                }}
              />
              <Btn kind="secondary" type="button" onClick={() => void runPreflight()}>
                Check
              </Btn>
            </div>
            <PreflightNotice state={preflight} />
          </FormField>

          {definitionsLoading ? (
            <div className="text-sm text-[var(--c-text-secondary)]">
              Loading registered definitions…
            </div>
          ) : manualOnly ? (
            <div className="app-alert-warning">
              Definitions unavailable. Enter the definition and version manually.
            </div>
          ) : (
            <div>
              <Btn
                kind="secondary"
                size="sm"
                type="button"
                onClick={() => setDefinitionMode(manualMode ? 'picker' : 'manual')}
              >
                {manualMode ? 'Use picker' : 'Enter manually'}
              </Btn>
            </div>
          )}

          <div className="grid gap-4 sm:grid-cols-2">
            <FormField label="Definition name">
              {manualMode ? (
                <>
                  <input
                    aria-invalid={definitionError}
                    className="app-input h-9 w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 text-sm"
                    value={definitionName}
                    onChange={(event) => handleDefinitionNameChange(event.target.value)}
                    list="engine-definition-names"
                  />
                  <datalist id="engine-definition-names">
                    {Array.from(definitionVersions.keys()).map((name) => (
                      <option key={name} value={name} />
                    ))}
                  </datalist>
                </>
              ) : (
                <select
                  aria-invalid={definitionError}
                  className="app-input h-9 w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 text-sm"
                  value={definitionName}
                  onChange={(event) => handleDefinitionNameChange(event.target.value)}
                >
                  <option value="">Select a definition</option>
                  {definitionNames.map((name) => {
                    const live = definitions.some(
                      (definition) =>
                        definition.definition_name === name && definition.live
                    );
                    return (
                      <option key={name} value={name} disabled={!live}>
                        {live ? name : `${name} — not live`}
                      </option>
                    );
                  })}
                </select>
              )}
            </FormField>
            <FormField label="Definition version">
              {manualMode ? (
                <>
                  <input
                    className="app-input h-9 w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 text-sm"
                    value={definitionVersion}
                    onChange={(event) => setDefinitionVersion(event.target.value)}
                    list="engine-definition-versions"
                  />
                  <datalist id="engine-definition-versions">
                    {versionSuggestions.map((version) => (
                      <option key={version} value={version} />
                    ))}
                  </datalist>
                </>
              ) : (
                <select
                  className="app-input h-9 w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 text-sm"
                  value={definitionVersion}
                  onChange={(event) => setDefinitionVersion(event.target.value)}
                >
                  <option value="">Select a version</option>
                  {pickerVersions.map((definition) => (
                    <option
                      key={definition.definition_version}
                      value={definition.definition_version}
                      disabled={!definition.live}
                    >
                      {definition.definition_version}
                    </option>
                  ))}
                </select>
              )}
            </FormField>
          </div>

          {!manualMode && staleDefinitions.length > 0 ? (
            <div className="grid gap-1">
              {staleDefinitions.map((definition) => (
                <p
                  key={`${definition.definition_name}:${definition.definition_version}`}
                  className="text-xs text-[var(--c-text-muted)]"
                >
                  {definition.definition_name} · {definition.definition_version} — last published{' '}
                  <DateTime value={definition.runtime_published_at} />
                </p>
              ))}
            </div>
          ) : null}

          <FormField label="Idempotency key" helper="Idempotency key — change only when retrying a prior start.">
            <input
              className="app-input h-9 w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 font-mono text-sm"
              value={requestKey}
              onChange={(event) => setRequestKey(event.target.value)}
            />
          </FormField>

          <FormField label="Input JSON">
            <textarea
              className="app-input min-h-28 w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 py-2 font-mono text-sm"
              placeholder='{"example": true}'
              value={inputText}
              onChange={(event) => setInputText(event.target.value)}
            />
          </FormField>

          {fieldError ? <div className="app-alert-error">{fieldError}</div> : null}
          {submitError ? <div className="app-alert-error">{submitError}</div> : null}
        </div>

        <div className="flex justify-end gap-2 border-t border-line px-5 py-4">
          <Btn kind="secondary" type="button" onClick={onClose}>
            Cancel
          </Btn>
          <Btn kind="primary" type="submit" disabled={submitting || definitionsLoading}>
            {submitting ? 'Starting…' : 'Start run'}
          </Btn>
        </div>
      </form>
    </Dialog>
  );
}

function FormField({
  children,
  helper,
  label,
}: {
  children: ReactNode;
  helper?: string;
  label: string;
}) {
  return (
    <label className="block">
      <span className="text-xs font-semibold text-[var(--c-text-primary)]">{label}</span>
      <div className="mt-1.5">{children}</div>
      {helper ? <span className="mt-1.5 block text-xs text-[var(--c-text-muted)]">{helper}</span> : null}
    </label>
  );
}

function PreflightNotice({
  state,
}: {
  state:
    | { state: 'idle' }
    | { state: 'checking' }
    | { state: 'available' }
    | { state: 'exists'; definition?: string; status?: EngineRunStatus }
    | { state: 'unknown'; message: string };
}) {
  if (state.state === 'idle') {
    return null;
  }
  if (state.state === 'checking') {
    return <p className="mt-2 text-xs text-[var(--c-text-muted)]">Checking instance key…</p>;
  }
  if (state.state === 'available') {
    return <p className="mt-2 text-xs text-[var(--c-green-text)]">Instance key is available.</p>;
  }
  if (state.state === 'exists') {
    return (
      <p className="mt-2 text-xs text-[var(--c-amber-text)]">
        Active instance exists{state.definition ? ` for ${state.definition}` : ''}{state.status ? ` (${state.status})` : ''}.
      </p>
    );
  }
  return (
    <p className="mt-2 text-xs text-[var(--c-amber-text)]">
      Preflight unavailable. Submit remains enabled. {state.message}
    </p>
  );
}
