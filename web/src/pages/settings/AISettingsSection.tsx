import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useId, useState, type FormEvent, type ReactNode } from 'react';
import { Lock, RefreshCw, ShieldAlert, X } from 'lucide-react';
import {
  ApiError,
  fetchAISettings,
  fetchProjects,
  testAISettings,
  updateAISettings,
  type AICapabilities,
  type AISettings,
  type AISettingsUpdate,
} from '../../api/client';
import { AI_SETTINGS_KEY, PROVIDER_LABELS } from '../../components/ai/aiSetup';
import { Btn } from '../../components/DebuggerKit';
import { DateTime } from '../../components/ui/DateTime';
import { useAIEnabled } from '../../hooks/useAIEnabled';
import { SettingsSection } from './SettingsSection';

type ModelField = 'provider' | 'base_url' | 'model' | 'fast_model';
type Draft = Partial<Record<ModelField, string>>;
type SetSettings = (next: AISettings | ((current: AISettings) => AISettings)) => void;

const MODEL_FIELDS: ModelField[] = ['provider', 'base_url', 'model', 'fast_model'];

const FIELD_ENV: Record<ModelField, string> = {
  provider: 'CONTINUA_AI_PROVIDER',
  base_url: 'CONTINUA_AI_BASE_URL',
  model: 'CONTINUA_AI_MODEL',
  fast_model: 'CONTINUA_AI_FAST_MODEL',
};

const KEY_SOURCE_LABELS = {
  env: 'the environment',
  keychain: 'the OS keychain',
  file: 'credentials.json',
} as const;

function fieldClass(readOnly: boolean): string {
  return `h-8 w-full min-w-0 rounded-[3px] border border-line-strong px-2 font-mono text-[13px] outline-none focus-visible:border-accent ${
    readOnly ? 'cursor-not-allowed border-dashed bg-code text-fg-2' : 'bg-panel text-fg'
  }`;
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Unknown error';
}

/**
 * The model, key, connection test and redaction flag of the AI features. It
 * does not show on a server without the ai flag (CONTINUA_AI_PREVIEW).
 */
export function AISettingsSection({ projectId }: { projectId?: string }) {
  const queryClient = useQueryClient();
  // The redaction flag belongs to the project.
  const queryKey = [...AI_SETTINGS_KEY, projectId ?? null];
  const enabled = useAIEnabled();
  const settingsQuery = useQuery({ queryKey, queryFn: fetchAISettings, enabled });
  const { data, error } = settingsQuery;

  if (!data && !error) {
    return null;
  }

  const setSettings: SetSettings = (next) => {
    queryClient.setQueryData<AISettings>(queryKey, (current) =>
      typeof next === 'function' ? current && next(current) : next
    );
  };

  return (
    <SettingsSection
      title="AI"
      description="The model that the AI features use: a hosted provider with your API key, or a local endpoint. Continua hosts no model."
    >
      {data ? (
        <AISettingsForm projectId={projectId} settings={data} setSettings={setSettings} />
      ) : (
        <div
          role="alert"
          className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-[3px] border border-err-line bg-err-bg px-3 py-2.5 text-xs text-err"
        >
          <span className="min-w-0 break-words">
            The AI settings failed to load: {errorMessage(error)}
          </span>
          <Btn
            className="ml-auto"
            disabled={settingsQuery.isFetching}
            kind="secondary"
            leadingIcon={RefreshCw}
            size="sm"
            onClick={() => void settingsQuery.refetch()}
          >
            Retry
          </Btn>
        </div>
      )}
    </SettingsSection>
  );
}

/**
 * The PUT body for the fields that differ from the saved settings. The server
 * gives a new provider its default base URL when the body has none, so the
 * body leaves that default out.
 */
function buildUpdate(settings: AISettings, draft: Draft, apiKey: string): AISettingsUpdate {
  const update: AISettingsUpdate = {};
  for (const field of MODEL_FIELDS) {
    const value = draft[field]?.trim();
    if (value !== undefined && value !== settings[field]) {
      update[field] = value;
    }
  }
  if (update.provider !== undefined && !settings.from_env.includes('base_url')) {
    const baseURL = (draft.base_url ?? settings.base_url).trim();
    const defaultBaseURL = settings.providers.find((p) => p.name === update.provider)?.base_url;
    if (baseURL === defaultBaseURL) {
      delete update.base_url;
    } else {
      update.base_url = baseURL;
    }
  }
  if (apiKey.trim()) {
    update.api_key = apiKey.trim();
  }
  return update;
}

function describeKey(key: AISettings['api_key']): string {
  if (!key.set || !key.source) {
    return 'No key saved.';
  }
  const ending = key.last4 ? `, ends in ••••${key.last4}` : '';
  return `Set from ${KEY_SOURCE_LABELS[key.source]}${ending}.`;
}

function AISettingsForm({
  projectId,
  settings,
  setSettings,
}: {
  projectId?: string;
  settings: AISettings;
  setSettings: SetSettings;
}) {
  const queryClient = useQueryClient();
  const [draft, setDraft] = useState<Draft>({});
  // The new key lives only in this state until Save sends it; the server
  // never returns it.
  const [apiKey, setApiKey] = useState('');
  const [busy, setBusy] = useState<'save' | 'test' | 'redact' | 'key' | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState('');
  const [consentOpen, setConsentOpen] = useState(false);
  const [confirmRemoveKey, setConfirmRemoveKey] = useState(false);
  const redactNoteId = useId();

  const locked = (field: ModelField | 'api_key') => settings.from_env.includes(field);
  const value = (field: ModelField) => draft[field] ?? settings[field];
  const provider = value('provider');
  const providerInfo = settings.providers.find((p) => p.name === provider);
  const update = buildUpdate(settings, draft, apiKey);
  const dirty = Object.keys(update).length > 0;
  // The key state in settings belongs to the saved provider: each provider has
  // its own key.
  const savedProvider = provider === settings.provider;
  const keyLocked = savedProvider && locked('api_key');
  const showKey = providerInfo?.needs_key || (savedProvider && settings.api_key.set);
  const canRemoveKey = savedProvider && settings.api_key.set && settings.api_key.source !== 'env';
  // Only OpenAI-compatible and local providers take another endpoint.
  const baseURLFixed = locked('base_url') || provider === 'anthropic';

  const edit = (field: ModelField, next: string) => {
    setDraft((current) => ({ ...current, [field]: next }));
    setNotice('');
  };

  // A new provider starts at its default endpoint with no model; the saved
  // provider gets its saved values back.
  const changeProvider = (name: string) => {
    const saved = name === settings.provider;
    const defaults: Record<Exclude<ModelField, 'provider'>, string> = {
      base_url: settings.providers.find((p) => p.name === name)?.base_url ?? '',
      model: '',
      fast_model: '',
    };
    setDraft((current) => {
      const next: Draft = { ...current, provider: name };
      for (const field of ['base_url', 'model', 'fast_model'] as const) {
        if (!locked(field)) {
          next[field] = saved ? settings[field] : defaults[field];
        }
      }
      return next;
    });
    setNotice('');
  };

  const save = async (): Promise<AISettings | null> => {
    try {
      const next = await updateAISettings(update);
      setSettings(next);
      setDraft({});
      setApiKey('');
      return next;
    } catch (err) {
      setError(
        err instanceof ApiError && err.code === 'set_by_env' && update.api_key !== undefined
          ? 'Save failed: an environment variable on the server sets the API key of this provider. Clear the API key field and save again.'
          : `Save failed: ${errorMessage(err)}`
      );
      return null;
    }
  };

  const runTest = async () => {
    try {
      const { fast_capabilities, ...capabilities } = await testAISettings();
      setSettings((current) => ({ ...current, capabilities, fast_capabilities }));
      setNotice('The connection works.');
    } catch (err) {
      if (err instanceof ApiError && err.code === 'consent_required') {
        setConsentOpen(true);
        return;
      }
      setError(`Test failed: ${errorMessage(err)}`);
      // The server keeps what it measured of the model when only the fast one fails.
      void queryClient.invalidateQueries({ queryKey: AI_SETTINGS_KEY });
    }
  };

  const start = (kind: NonNullable<typeof busy>) => {
    setBusy(kind);
    setError(null);
    setNotice('');
  };

  const handleSave = async (event: FormEvent) => {
    event.preventDefault();
    if (!dirty || busy) {
      return;
    }
    start('save');
    if (await save()) {
      setNotice('Saved.');
    }
    setBusy(null);
  };

  // A test runs on the saved settings, so it saves unsaved changes first. The
  // test can send the key, so a remote host needs consent before it.
  const handleTest = async () => {
    start('test');
    const current = dirty ? await save() : settings;
    if (current?.consent_required) {
      setConsentOpen(true);
    } else if (current) {
      await runTest();
    }
    setBusy(null);
  };

  const acceptConsent = async () => {
    setConsentOpen(false);
    start('test');
    try {
      setSettings(await updateAISettings({ consent_host: settings.remote_host }));
      await runTest();
    } catch (err) {
      setError(`Saving the consent failed: ${errorMessage(err)}`);
    }
    setBusy(null);
  };

  const changeRedact = async (redact: boolean) => {
    start('redact');
    try {
      setSettings(await updateAISettings({ redact }));
    } catch (err) {
      setError(`Changing redaction failed: ${errorMessage(err)}`);
    }
    setBusy(null);
  };

  const removeKey = async () => {
    setConfirmRemoveKey(false);
    start('key');
    try {
      setSettings(await updateAISettings({ api_key: '' }));
      setNotice('The key is removed.');
    } catch (err) {
      setError(`Removing the key failed: ${errorMessage(err)}`);
    }
    setBusy(null);
  };

  const envNote = (field: ModelField) => (locked(field) ? `Set by ${FIELD_ENV[field]}` : undefined);
  const hostedProviders = settings.providers.filter((p) => p.needs_key);
  const localProviders = settings.providers.filter((p) => !p.needs_key);

  return (
    <div className="flex flex-col gap-4">
      {settings.provider ? null : (
        <div className="rounded-[3px] border border-line-strong bg-panel px-3.5 py-2.5">
          <p className="m-0 font-medium text-fg">No model configured</p>
          <p className="m-0 mt-0.5 text-xs text-fg-2">
            Pick a provider: a hosted model with your API key, or a local endpoint such as Ollama.
          </p>
        </div>
      )}

      <form className="flex flex-col gap-3" onSubmit={handleSave}>
        <fieldset
          disabled={busy !== null}
          className="m-0 grid min-w-0 gap-3 border-0 p-0 sm:grid-cols-2"
        >
          <Field label="Provider" note={envNote('provider')} readOnly={locked('provider')}>
            {(control) => (
              <select
                {...control}
                disabled={locked('provider')}
                value={provider}
                onChange={(event) => changeProvider(event.target.value)}
              >
                <option value="">None</option>
                <optgroup label="Hosted, with your API key">
                  {hostedProviders.map((p) => (
                    <option key={p.name} value={p.name}>
                      {PROVIDER_LABELS[p.name] ?? p.name}
                    </option>
                  ))}
                </optgroup>
                <optgroup label="Local endpoint">
                  {localProviders.map((p) => (
                    <option key={p.name} value={p.name}>
                      {PROVIDER_LABELS[p.name] ?? p.name}
                    </option>
                  ))}
                </optgroup>
              </select>
            )}
          </Field>

          {provider ? (
            <>
              <Field label="Base URL" note={envNote('base_url')} readOnly={baseURLFixed}>
                {(control) => (
                  <input
                    {...control}
                    readOnly={baseURLFixed}
                    spellCheck={false}
                    value={value('base_url')}
                    onChange={(event) => edit('base_url', event.target.value)}
                  />
                )}
              </Field>
              <Field label="Model" note={envNote('model')} readOnly={locked('model')}>
                {(control) => (
                  <input
                    {...control}
                    readOnly={locked('model')}
                    spellCheck={false}
                    value={value('model')}
                    onChange={(event) => edit('model', event.target.value)}
                  />
                )}
              </Field>
              <Field
                label="Fast model"
                note={envNote('fast_model') ?? 'When empty, the model above does the quick steps.'}
                readOnly={locked('fast_model')}
              >
                {(control) => (
                  <input
                    {...control}
                    readOnly={locked('fast_model')}
                    spellCheck={false}
                    value={value('fast_model')}
                    onChange={(event) => edit('fast_model', event.target.value)}
                  />
                )}
              </Field>
              {showKey ? (
                <Field
                  label="API key"
                  note={
                    savedProvider
                      ? describeKey(settings.api_key)
                      : 'Save to see whether this provider already has a key.'
                  }
                  readOnly={keyLocked}
                >
                  {(control) => (
                    <input
                      {...control}
                      // Keep password managers from offering to save or fill the key.
                      autoComplete="new-password"
                      data-1p-ignore="true"
                      data-lpignore="true"
                      placeholder={
                        keyLocked
                          ? ''
                          : savedProvider && settings.api_key.set
                            ? 'Enter a new key to replace it'
                            : 'Paste the API key'
                      }
                      readOnly={keyLocked}
                      spellCheck={false}
                      type="password"
                      value={apiKey}
                      onChange={(event) => {
                        setApiKey(event.target.value);
                        setNotice('');
                      }}
                    />
                  )}
                </Field>
              ) : null}
            </>
          ) : null}
        </fieldset>

        {canRemoveKey && settings.api_key.source ? (
          <div className="flex flex-wrap items-center gap-2 text-xs text-fg-2">
            {confirmRemoveKey ? (
              <>
                <span>Remove the key from {KEY_SOURCE_LABELS[settings.api_key.source]}?</span>
                <Btn kind="secondary" size="sm" type="button" onClick={() => void removeKey()}>
                  Remove
                </Btn>
                <Btn kind="ghost" size="sm" type="button" onClick={() => setConfirmRemoveKey(false)}>
                  Cancel
                </Btn>
              </>
            ) : (
              <Btn
                kind="ghost"
                size="sm"
                type="button"
                disabled={busy !== null}
                onClick={() => setConfirmRemoveKey(true)}
              >
                Remove stored key
              </Btn>
            )}
          </div>
        ) : null}

        {settings.from_env.length > 0 ? (
          <p className="m-0 text-xs text-fg-3">
            Environment variables set the read-only fields. Change them where the server starts.
          </p>
        ) : null}

        <div className="flex flex-wrap items-center gap-2">
          <Btn kind="primary" size="sm" type="submit" disabled={!dirty || busy !== null}>
            {busy === 'save' ? 'Saving…' : 'Save'}
          </Btn>
          <Btn
            kind="secondary"
            size="sm"
            type="button"
            disabled={!provider || !value('model').trim() || busy !== null}
            onClick={() => void handleTest()}
          >
            {busy === 'test' ? 'Testing…' : 'Test connection'}
          </Btn>
          <span role="status" className="text-xs text-fg-2">
            {notice}
          </span>
        </div>
      </form>

      {error ? (
        <div
          role="alert"
          className="rounded-[3px] border border-err-line bg-err-bg px-3 py-2.5 text-xs text-err"
        >
          {error}
        </div>
      ) : null}

      {settings.provider ? (
        <CapabilitiesSummary
          capabilities={settings.capabilities}
          withoutTools="This model does not call tools. The trace copilot can only summarize, and Investigate stays off."
        />
      ) : null}
      {settings.fast_capabilities ? (
        <div className="flex flex-col gap-1.5">
          <p className="m-0 text-xs text-fg-2">Fast model {settings.fast_model}</p>
          <CapabilitiesSummary
            capabilities={settings.fast_capabilities}
            withoutTools="This model does not call tools. It can only summarize."
          />
        </div>
      ) : null}

      <div className="flex flex-col gap-1 border-t border-line pt-4">
        <label className="flex w-fit cursor-pointer items-center gap-2 text-[13px] font-medium text-fg">
          <input
            aria-describedby={redactNoteId}
            checked={settings.redact}
            className="h-[13px] w-[13px] accent-[var(--accent)]"
            disabled={busy !== null}
            type="checkbox"
            onChange={(event) => void changeRedact(event.target.checked)}
          />
          Redact secrets and PII
        </label>
        <p id={redactNoteId} className="m-0 text-xs text-fg-2">
          Before data from this project goes to a model, API keys, tokens, passwords, emails,
          phone numbers and card numbers become placeholders.
        </p>
      </div>

      {consentOpen ? (
        <ConsentDialog
          host={settings.remote_host}
          keySet={settings.api_key.set}
          projectId={projectId}
          redact={settings.redact}
          onAccept={() => void acceptConsent()}
          onCancel={() => setConsentOpen(false)}
        />
      ) : null}
    </div>
  );
}

function Field({
  children,
  label,
  note,
  readOnly = false,
}: {
  children: (control: { id: string; className: string; 'aria-describedby'?: string }) => ReactNode;
  label: string;
  note?: string;
  readOnly?: boolean;
}) {
  const id = useId();
  const noteId = `${id}-note`;

  return (
    <div className="flex min-w-0 flex-col gap-1">
      <label htmlFor={id} className="inline-flex items-center gap-1 text-xs text-fg-2">
        {label}
        {readOnly ? <Lock aria-hidden="true" className="h-3 w-3 text-fg-3" /> : null}
      </label>
      {children({ id, className: fieldClass(readOnly), 'aria-describedby': note ? noteId : undefined })}
      {note ? (
        <p id={noteId} className="m-0 text-[11px] text-fg-3">
          {note}
        </p>
      ) : null}
    </div>
  );
}

function CapabilitiesSummary({
  capabilities,
  withoutTools,
}: {
  capabilities?: AICapabilities;
  withoutTools: string;
}) {
  if (!capabilities?.tested_at) {
    return (
      <p className="m-0 text-xs text-fg-3">
        Not tested yet. Test the connection to see what the model can do.
      </p>
    );
  }

  return (
    <div className="flex flex-col gap-1.5">
      <dl className="m-0 flex flex-wrap gap-x-6 gap-y-1 text-xs">
        <Capability label="Tool calls" value={capabilities.tools ? 'Yes' : 'No'} />
        <Capability label="Parallel tool calls" value={capabilities.parallel_tools ? 'Yes' : 'No'} />
        <Capability
          label="Context window"
          value={`${capabilities.context_window.toLocaleString()} tokens`}
        />
        <Capability label="Tested" value={<DateTime relative value={capabilities.tested_at} />} />
      </dl>
      {capabilities.tools ? null : (
        <p className="m-0 text-xs text-warn">{withoutTools}</p>
      )}
    </div>
  );
}

function Capability({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="flex gap-1.5">
      <dt className="text-fg-3">{label}</dt>
      <dd className="m-0 font-medium text-fg">{value}</dd>
    </div>
  );
}

function ConsentDialog({
  host,
  keySet,
  projectId,
  redact,
  onAccept,
  onCancel,
}: {
  host: string;
  keySet: boolean;
  projectId?: string;
  redact: boolean;
  onAccept: () => void;
  onCancel: () => void;
}) {
  const titleId = useId();
  const projectsQuery = useQuery({ queryKey: ['projects'], queryFn: fetchProjects });
  const projectName =
    projectsQuery.data?.projects.find((project) => project.id === projectId)?.name ??
    'this project';
  const hostName = <span className="font-mono text-fg">{host}</span>;
  const project = <span className="font-semibold text-fg">{projectName}</span>;

  useEffect(() => {
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        onCancel();
      }
    };
    window.addEventListener('keydown', closeOnEscape);
    return () => window.removeEventListener('keydown', closeOnEscape);
  }, [onCancel]);

  return (
    <div className="fixed inset-0 z-[90] flex items-center justify-center bg-black/40 p-4">
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="w-full max-w-md rounded-[3px] border border-line-strong bg-panel text-fg shadow-2xl"
      >
        <div className="flex items-start gap-3 border-b border-line px-5 py-4">
          <ShieldAlert aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-warn" />
          <div className="min-w-0 flex-1">
            <h2 id={titleId} className="m-0 text-[15px] font-semibold">
              Send data to {host}?
            </h2>
            {keySet ? (
              <p className="m-0 mt-1.5 text-[13px] text-fg-2">
                The connection test sends your API key to {hostName}.
              </p>
            ) : null}
            <p className="m-0 mt-1.5 text-[13px] text-fg-2">
              After you agree, the AI features can send trace data to {hostName}. The consent
              covers this host for all projects, not only {project}.
            </p>
            <p className="m-0 mt-1.5 text-xs text-fg-3">
              {redact
                ? `Redaction is on for ${projectName}: secrets and PII become placeholders first.`
                : `Redaction is off for ${projectName}.`}
            </p>
          </div>
          <button
            type="button"
            aria-label="Close"
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg"
            onClick={onCancel}
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </div>
        <div className="flex justify-end gap-2 px-5 py-3.5">
          <Btn autoFocus kind="secondary" type="button" onClick={onCancel}>
            Cancel
          </Btn>
          <Btn kind="primary" type="button" onClick={onAccept}>
            Agree and test
          </Btn>
        </div>
      </div>
    </div>
  );
}
