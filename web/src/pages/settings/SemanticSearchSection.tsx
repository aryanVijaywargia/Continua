import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useRef, useState, type FormEvent } from 'react';
import { RefreshCw } from 'lucide-react';
import {
  deleteSemanticIndex,
  fetchAISettings,
  fetchSemanticSettings,
  updateSemanticSettings,
  type AIProviders,
  type AISettings,
  type SemanticSettings,
  type SemanticSettingsUpdate,
} from '../../api/client';
import { AI_PROVIDERS_KEY, AI_SETTINGS_KEY, BASE_URL_EXAMPLES } from '../../components/ai/aiSetup';
import { Btn } from '../../components/DebuggerKit';
import { useAIEnabled } from '../../hooks/useAIEnabled';
import { formatTokens } from '../../utils/format';
import { queryErrorMessage } from '../traceDetail/queryError';
import { ConsentDialog, Fact, Field, ProviderOptions } from './AIControls';
import { ProviderKeyDialog } from './ProviderKeyDialog';
import { ProviderKeyField } from './ProviderKeyField';
import { SettingsSection } from './SettingsSection';
import { useProviderKeys } from './useProviderKeys';

type Draft = Pick<SemanticSettingsUpdate, 'enabled' | 'provider' | 'base_url' | 'model'>;

/**
 * The embedding model and the index of the semantic search. It shows with the AI
 * section, whose query it shares.
 */
export function SemanticSearchSection({ projectId }: { projectId?: string }) {
  const queryClient = useQueryClient();
  const enabled = useAIEnabled();
  const { data: aiSettings } = useQuery({
    queryKey: [...AI_SETTINGS_KEY, projectId ?? null],
    queryFn: fetchAISettings,
    enabled,
  });
  const queryKey = ['ai-semantic', projectId ?? null];
  const { data, error, isFetching, refetch } = useQuery({
    queryKey,
    queryFn: fetchSemanticSettings,
    enabled: aiSettings !== undefined,
  });
  const keysQuery = useProviderKeys(projectId);

  if (!aiSettings || (!data && !error)) {
    return null;
  }

  return (
    <SettingsSection
      title="Semantic search"
      description="Finds traces and spans by meaning, for the copilot and MCP clients. An embedding model reads the text of each LLM, tool, agent and failed span."
    >
      {!data ? (
        <p role="alert" className="m-0 text-xs text-err">
          The semantic search settings failed to load: {queryErrorMessage(error)}
        </p>
      ) : data.supported ? (
        <SemanticSearchForm
          projectId={projectId}
          aiSettings={aiSettings}
          keysFailed={keysQuery.isError}
          providerKeys={keysQuery.data}
          refreshing={isFetching}
          settings={data}
          onChange={(next) => {
            queryClient.setQueryData(queryKey, next);
            void queryClient.invalidateQueries({ queryKey: AI_PROVIDERS_KEY });
          }}
          onRefresh={() => void refetch()}
        />
      ) : (
        <p className="m-0 text-xs text-fg-2">
          This server stores its data in Postgres. Semantic search needs the default SQLite store.
        </p>
      )}
    </SettingsSection>
  );
}

function SemanticSearchForm({
  aiSettings,
  keysFailed,
  projectId,
  providerKeys,
  refreshing,
  settings,
  onChange,
  onRefresh,
}: {
  aiSettings: AISettings;
  keysFailed: boolean;
  projectId?: string;
  providerKeys?: AIProviders;
  refreshing: boolean;
  settings: SemanticSettings;
  onChange: (next: SemanticSettings) => void;
  onRefresh: () => void;
}) {
  const [draft, setDraft] = useState<Draft>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState('');
  const [consentOpen, setConsentOpen] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [keyOpen, setKeyOpen] = useState(false);
  const sectionRef = useRef<HTMLDivElement>(null);

  const current = { ...settings, ...draft };
  const provider = settings.providers.find((p) => p.name === current.provider);
  const needsBaseURL = provider?.base_url === '';
  const dirty = (['enabled', 'provider', 'base_url', 'model'] as const).some(
    (field) => current[field] !== settings[field]
  );

  const edit = (change: Draft) => {
    setDraft((previous) => ({ ...previous, ...change }));
    setNotice('');
  };

  const changeProvider = (name: string) => {
    const defaults = settings.providers.find((p) => p.name === name);
    const saved = name === settings.provider;
    edit({
      provider: name,
      base_url: saved ? settings.base_url : (defaults?.base_url ?? ''),
      model: saved ? settings.model : (defaults?.embedding_model ?? ''),
    });
  };

  const run = async (action: string, work: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    setNotice('');
    try {
      await work();
    } catch (err) {
      setError(`${action} failed: ${queryErrorMessage(err)}`);
    }
    setBusy(false);
  };

  const save = (event: FormEvent) => {
    event.preventDefault();
    void run('Save', async () => {
      const next = await updateSemanticSettings(draft);
      onChange(next);
      setDraft({});
      if (next.enabled && next.consent_required) {
        setConsentOpen(true);
      } else {
        setNotice('Saved.');
      }
    });
  };

  const acceptConsent = () => {
    setConsentOpen(false);
    void run('Saving the consent', async () => {
      onChange(await updateSemanticSettings({ consent_host: settings.remote_host }));
      setNotice('Saved.');
    });
  };

  const deleteIndex = () => {
    setConfirmDelete(false);
    void run('Deleting the index', async () => {
      onChange(await deleteSemanticIndex());
      setNotice('The index is deleted.');
    });
  };

  return (
    <div ref={sectionRef} tabIndex={-1} className="flex flex-col gap-4 outline-none">
      <form className="flex flex-col gap-3" onSubmit={save}>
        <label className="flex w-fit cursor-pointer items-center gap-2 text-[13px] font-medium text-fg">
          <input
            checked={current.enabled}
            className="h-[13px] w-[13px] accent-[var(--accent)]"
            disabled={busy}
            type="checkbox"
            onChange={(event) => edit({ enabled: event.target.checked })}
          />
          Turn on semantic search for all projects
        </label>
        <fieldset disabled={busy} className="m-0 grid min-w-0 gap-3 border-0 p-0 sm:grid-cols-2">
          <Field label="Embedding provider">
            {(control) => (
              <select
                {...control}
                value={current.provider}
                onChange={(event) => changeProvider(event.target.value)}
              >
                <ProviderOptions keys={providerKeys?.keys} providers={settings.providers} />
              </select>
            )}
          </Field>
          {provider ? (
            <>
              <Field
                label="Base URL"
                note={`${needsBaseURL ? `Example: ${BASE_URL_EXAMPLES[current.provider]}. ` : ''}A new URL keeps the index. Delete the index if the new server has other vectors for the same model name.`}
              >
                {(control) => (
                  <input
                    {...control}
                    required={needsBaseURL}
                    spellCheck={false}
                    value={current.base_url}
                    onChange={(event) => edit({ base_url: event.target.value })}
                  />
                )}
              </Field>
              <Field
                label="Embedding model"
                note="Another provider or model starts the index again at the next search."
              >
                {(control) => (
                  <input
                    {...control}
                    spellCheck={false}
                    value={current.model}
                    onChange={(event) => edit({ model: event.target.value })}
                  />
                )}
              </Field>
              <ProviderKeyField
                baseURL={current.base_url}
                data={providerKeys}
                failed={keysFailed}
                provider={provider}
                // CONTINUA_AI_API_KEY is only for the server of the chat model.
                shared={
                  providerKeys?.env_chat_key &&
                  current.provider === aiSettings.provider &&
                  current.base_url === aiSettings.base_url
                }
                onEdit={() => setKeyOpen(true)}
              />
            </>
          ) : null}
        </fieldset>
        <div className="flex flex-wrap items-center gap-2">
          <Btn disabled={!dirty || busy} kind="primary" size="sm" type="submit">
            Save
          </Btn>
          <span role="status" className="text-xs text-fg-2">
            {notice}
          </span>
        </div>
      </form>

      {settings.enabled && settings.consent_required ? (
        <div className="flex flex-wrap items-center gap-2 text-xs text-warn">
          <span>The search stays off until you agree to send data to {settings.remote_host}.</span>
          <Btn disabled={busy} kind="secondary" size="sm" type="button" onClick={() => setConsentOpen(true)}>
            Review
          </Btn>
        </div>
      ) : null}
      {error ? (
        <div
          role="alert"
          className="rounded-[3px] border border-err-line bg-err-bg px-3 py-2.5 text-xs text-err"
        >
          {error}
        </div>
      ) : null}

      <div className="flex flex-col gap-2 border-t border-line pt-4">
        <IndexSummary settings={settings} />
        <div className="flex flex-wrap items-center gap-2 text-xs text-fg-2">
          <Btn
            disabled={refreshing}
            kind="ghost"
            leadingIcon={RefreshCw}
            size="sm"
            type="button"
            onClick={onRefresh}
          >
            Refresh
          </Btn>
          {!settings.index.stored ? null : confirmDelete ? (
            <>
              <span>Delete the index of this project?</span>
              <Btn kind="secondary" size="sm" type="button" onClick={deleteIndex}>
                Delete
              </Btn>
              <Btn kind="ghost" size="sm" type="button" onClick={() => setConfirmDelete(false)}>
                Cancel
              </Btn>
            </>
          ) : (
            <Btn disabled={busy} kind="ghost" size="sm" type="button" onClick={() => setConfirmDelete(true)}>
              Delete index
            </Btn>
          )}
        </div>
      </div>

      {keyOpen && providerKeys ? (
        <ProviderKeyDialog
          data={providerKeys}
          target={{ provider: current.provider, baseURL: current.base_url }}
          onClose={() => setKeyOpen(false)}
          onSaved={() => setNotice('The key is saved.')}
        />
      ) : null}
      {consentOpen ? (
        <ConsentDialog
          acceptLabel="Agree"
          host={settings.remote_host}
          keySender={settings.key_set ? 'Semantic search' : undefined}
          projectId={projectId}
          redact={aiSettings.redact}
          returnFocusRef={sectionRef}
          onAccept={acceptConsent}
          onCancel={() => setConsentOpen(false)}
        />
      ) : null}
    </div>
  );
}

function IndexSummary({ settings }: { settings: SemanticSettings }) {
  const { index, daily_token_cap: cap, tokens_today: used } = settings;
  return (
    <>
      <dl className="m-0 flex flex-wrap gap-x-6 gap-y-1 text-xs">
        {/* Rounded down, so 100% means that nothing is left. */}
        <Fact label="Index of this project" value={`${Math.floor(index.coverage * 100)}%`} />
        <Fact label="Documents" value={index.documents.toLocaleString()} />
        <Fact
          label="AI tokens today"
          value={cap === 0 ? `${formatTokens(used)}, no cap` : `${formatTokens(used)} of ${formatTokens(cap)}`}
        />
      </dl>
      {index.remaining_documents > 0 ? (
        <p className="m-0 text-xs text-fg-2">
          About {index.remaining_documents.toLocaleString()} documents are left, or{' '}
          {formatTokens(index.remaining_tokens)} tokens. The index starts with the first semantic
          search of the project, and stops at the daily token cap.
        </p>
      ) : null}
      {index.skipped_documents > 0 ? (
        <p className="m-0 text-xs text-fg-2">
          The model refused {index.skipped_documents.toLocaleString()} of the documents, so a semantic
          search does not find them. Delete the index to try them again.
        </p>
      ) : null}
      {index.stored && index.documents === 0 ? (
        <p className="m-0 text-xs text-fg-2">
          The stored index is of earlier settings. The next semantic search replaces it.
        </p>
      ) : null}
      {index.error ? <p className="m-0 text-xs text-warn">The index stopped: {index.error}</p> : null}
    </>
  );
}
