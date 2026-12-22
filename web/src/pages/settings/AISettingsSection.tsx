import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useId, useState, type FormEvent } from 'react';
import { RefreshCw } from 'lucide-react';
import {
  ApiError,
  fetchAISettings,
  testAISettings,
  updateAISettings,
  type AICapabilities,
  type AIProviders,
  type AISettings,
  type AISettingsUpdate,
} from '../../api/client';
import { AI_PROVIDERS_KEY, AI_SETTINGS_KEY, BASE_URL_EXAMPLES } from '../../components/ai/aiSetup';
import { Btn } from '../../components/DebuggerKit';
import { DateTime } from '../../components/ui/DateTime';
import { useAIEnabled } from '../../hooks/useAIEnabled';
import { AI_TRACES_PROJECT } from '../../utils/startProject';
import { ConsentDialog, Fact, Field, ProviderOptions } from './AIControls';
import { PlanNotice, PlanState } from './PlanFields';
import { ProviderKeyDialog } from './ProviderKeyDialog';
import { ProviderKeyField } from './ProviderKeyField';
import { SettingsSection } from './SettingsSection';
import { usePlanModels } from './usePlanModels';
import { useProviderKeys } from './useProviderKeys';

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

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Unknown error';
}

/**
 * The model, connection test and redaction flag of the AI features. It
 * does not show on a server without the ai flag (CONTINUA_AI_PREVIEW).
 */
export function AISettingsSection({ projectId }: { projectId?: string }) {
  const queryClient = useQueryClient();
  // The redaction flag belongs to the project.
  const queryKey = [...AI_SETTINGS_KEY, projectId ?? null];
  const enabled = useAIEnabled();
  const settingsQuery = useQuery({ queryKey, queryFn: fetchAISettings, enabled });
  const { data, error } = settingsQuery;
  const keysQuery = useProviderKeys(projectId);

  if (!data && !error) {
    return null;
  }

  const setSettings: SetSettings = (next) => {
    queryClient.setQueryData<AISettings>(queryKey, (current) =>
      typeof next === 'function' ? current && next(current) : next
    );
    // The list of the keys names the provider in use.
    void queryClient.invalidateQueries({ queryKey: AI_PROVIDERS_KEY });
  };

  return (
    <SettingsSection
      title="AI"
      description="The model that the AI features use: a hosted provider with your API key or your ChatGPT plan, or a local endpoint. Continua hosts no model."
    >
      {data ? (
        <AISettingsForm
          keysFailed={keysQuery.isError}
          projectId={projectId}
          providerKeys={keysQuery.data}
          settings={data}
          setSettings={setSettings}
        />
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
function buildUpdate(settings: AISettings, draft: Draft): AISettingsUpdate {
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
  return update;
}

function AISettingsForm({
  keysFailed,
  projectId,
  providerKeys,
  settings,
  setSettings,
}: {
  keysFailed: boolean;
  projectId?: string;
  providerKeys?: AIProviders;
  settings: AISettings;
  setSettings: SetSettings;
}) {
  const queryClient = useQueryClient();
  const [draft, setDraft] = useState<Draft>({});
  const [busy, setBusy] = useState<'save' | 'test' | 'flag' | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState('');
  const [consentOpen, setConsentOpen] = useState(false);
  const [keyOpen, setKeyOpen] = useState(false);

  const locked = (field: ModelField) => settings.from_env.includes(field);
  const value = (field: ModelField) => draft[field] ?? settings[field];
  const provider = value('provider');
  const providerInfo = settings.providers.find((p) => p.name === provider);
  const usesPlan = providerInfo?.sign_in === 'plan';
  const signedIn = Boolean(
    providerKeys?.sign_ins.some((s) => s.provider === provider && s.state === 'signed_in')
  );
  const planModels = usePlanModels(usesPlan && signedIn);
  const needsBaseURL = providerInfo?.base_url === '';
  const update = buildUpdate(settings, draft);
  const dirty = Object.keys(update).length > 0;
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
      return next;
    } catch (err) {
      setError(`Save failed: ${errorMessage(err)}`);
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
    start('flag');
    try {
      setSettings(await updateAISettings({ redact }));
      // The semantic index follows the flag.
      void queryClient.invalidateQueries({ queryKey: ['ai-semantic', projectId ?? null] });
    } catch (err) {
      setError(`Changing redaction failed: ${errorMessage(err)}`);
    }
    setBusy(null);
  };

  const changeTraceRuns = async (traceRuns: boolean) => {
    start('flag');
    try {
      setSettings(await updateAISettings({ trace_runs: traceRuns }));
    } catch (err) {
      setError(`Changing the tracing of AI runs failed: ${errorMessage(err)}`);
    }
    setBusy(null);
  };

  const envNote = (field: ModelField) => (locked(field) ? `Set by ${FIELD_ENV[field]}` : undefined);

  return (
    <div className="flex flex-col gap-4">
      {settings.provider ? null : (
        <div className="rounded-[3px] border border-line-strong bg-panel px-3.5 py-2.5">
          <p className="m-0 font-medium text-fg">No model configured</p>
          <p className="m-0 mt-0.5 text-xs text-fg-2">
            Pick a provider: a hosted model with your API key or your ChatGPT plan, or a local
            endpoint such as Ollama.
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
                <ProviderOptions keys={providerKeys?.keys} providers={settings.providers} />
              </select>
            )}
          </Field>

          {providerInfo ? (
            <>
              {usesPlan ? (
                <PlanState signedIn={signedIn} />
              ) : (
                <Field
                  label="Base URL"
                  note={
                    envNote('base_url') ??
                    (needsBaseURL ? `Example: ${BASE_URL_EXAMPLES[provider]}` : undefined)
                  }
                  readOnly={baseURLFixed}
                >
                  {(control) => (
                    <input
                      {...control}
                      readOnly={baseURLFixed}
                      required={needsBaseURL}
                      spellCheck={false}
                      value={value('base_url')}
                      onChange={(event) => edit('base_url', event.target.value)}
                    />
                  )}
                </Field>
              )}
              <Field
                label="Model"
                note={envNote('model') ?? planModels.note}
                readOnly={locked('model')}
              >
                {(control) => (
                  <input
                    {...control}
                    {...planModels.input}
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
                    {...planModels.input}
                    readOnly={locked('fast_model')}
                    spellCheck={false}
                    value={value('fast_model')}
                    onChange={(event) => edit('fast_model', event.target.value)}
                  />
                )}
              </Field>
              {planModels.options}
              {usesPlan ? null : (
                <ProviderKeyField
                  baseURL={value('base_url')}
                  data={providerKeys}
                  failed={keysFailed}
                  provider={providerInfo}
                  shared={providerKeys?.env_chat_key}
                  onEdit={() => setKeyOpen(true)}
                />
              )}
            </>
          ) : null}
        </fieldset>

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
            busy={busy !== null}
            disabled={!provider || !value('base_url').trim() || !value('model').trim()}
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

      <div className="flex flex-col gap-4 border-t border-line pt-4">
        <Flag
          checked={settings.redact}
          disabled={busy !== null}
          label="Redact secrets and PII"
          note="Before data from this project goes to a model, API keys, tokens, passwords, emails, phone numbers and card numbers become placeholders."
          onChange={(checked) => void changeRedact(checked)}
        />
        <Flag
          checked={settings.trace_runs}
          disabled={busy !== null}
          label="Trace AI runs"
          note={`Each AI run of any project adds a trace to the project ${AI_TRACES_PROJECT}: the model turns and tool calls with their times, tokens and sizes. It holds no question, answer or recorded data. A run about ${AI_TRACES_PROJECT} adds none.`}
          onChange={(checked) => void changeTraceRuns(checked)}
        />
      </div>

      {keyOpen && providerKeys ? (
        <ProviderKeyDialog
          data={providerKeys}
          target={{ provider, baseURL: value('base_url') }}
          onClose={() => setKeyOpen(false)}
          onSaved={() => setNotice('The key is saved.')}
        />
      ) : null}
      {consentOpen || busy ? null : <PlanNotice settings={settings} />}
      {consentOpen ? (
        <ConsentDialog
          acceptLabel="Agree and test"
          host={settings.remote_host}
          keySender={
            settings.api_key.set && settings.api_key.source !== 'sign_in'
              ? 'The connection test'
              : undefined
          }
          projectId={projectId}
          redact={settings.redact}
          onAccept={() => void acceptConsent()}
          onCancel={() => setConsentOpen(false)}
        />
      ) : null}
    </div>
  );
}

function Flag({
  checked,
  disabled,
  label,
  note,
  onChange,
}: {
  checked: boolean;
  disabled: boolean;
  label: string;
  note: string;
  onChange: (checked: boolean) => void;
}) {
  const noteId = useId();
  return (
    <div className="flex flex-col gap-1">
      <label className="flex w-fit cursor-pointer items-center gap-2 text-[13px] font-medium text-fg">
        <input
          aria-describedby={noteId}
          checked={checked}
          className="h-[13px] w-[13px] accent-[var(--accent)]"
          disabled={disabled}
          type="checkbox"
          onChange={(event) => onChange(event.target.checked)}
        />
        {label}
      </label>
      <p id={noteId} className="m-0 text-xs text-fg-2">
        {note}
      </p>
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
        <Fact label="Tool calls" value={capabilities.tools ? 'Yes' : 'No'} />
        <Fact label="Parallel tool calls" value={capabilities.parallel_tools ? 'Yes' : 'No'} />
        <Fact
          label="Context window"
          value={`${capabilities.context_window.toLocaleString()} tokens`}
        />
        <Fact label="Tested" value={<DateTime relative value={capabilities.tested_at} />} />
      </dl>
      {capabilities.tools ? null : (
        <p className="m-0 text-xs text-warn">{withoutTools}</p>
      )}
    </div>
  );
}
