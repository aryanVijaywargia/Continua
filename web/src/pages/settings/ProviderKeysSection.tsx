import { useQueryClient } from '@tanstack/react-query';
import { useRef, useState } from 'react';
import { Lock, Plus } from 'lucide-react';
import { checkAIProviders, type AIProviderKey } from '../../api/client';
import { AI_PROVIDERS_KEY, describeKey, PROVIDER_LABELS } from '../../components/ai/aiSetup';
import { Btn } from '../../components/DebuggerKit';
import { queryErrorMessage } from '../traceDetail/queryError';
import { PlanSignIn } from './PlanSignIn';
import { ProviderKeyDialog, RemoveKeyDialog } from './ProviderKeyDialog';
import { SettingsSection } from './SettingsSection';
import { useProviderKeys } from './useProviderKeys';

/**
 * The API keys of all model providers. It shows the providers that have a key or are in use;
 * the others are behind "Add a provider".
 */
export function ProviderKeysSection({ projectId }: { projectId?: string }) {
  const queryClient = useQueryClient();
  const { data, error } = useProviderKeys(projectId);
  const [editing, setEditing] = useState<'new' | AIProviderKey | null>(null);
  const [removing, setRemoving] = useState<AIProviderKey | null>(null);
  const [checking, setChecking] = useState(false);
  const [checkError, setCheckError] = useState('');
  const [notice, setNotice] = useState('');
  // Gets the focus when a dialog closes and the button that opened it is gone.
  const listRef = useRef<HTMLDivElement>(null);

  if (!data && !error) {
    return null;
  }

  const check = async () => {
    setChecking(true);
    setCheckError('');
    setNotice('');
    try {
      queryClient.setQueryData(AI_PROVIDERS_KEY, await checkAIProviders());
      setNotice('The list matches the keychain.');
    } catch (err) {
      setCheckError(`The check failed: ${queryErrorMessage(err)}`);
    }
    setChecking(false);
  };

  return (
    <SettingsSection
      title="Model providers"
      description="The API keys and the sign-in that the AI model and semantic search use. A key goes to its provider only when one of them uses it."
    >
      {data ? (
        <div ref={listRef} tabIndex={-1} className="flex flex-col gap-3 outline-none">
          {data.keys.length > 0 ? (
            <ul
              aria-label="Provider keys"
              className="m-0 list-none divide-y divide-line rounded-[3px] border border-line-strong bg-panel p-0"
            >
              {data.keys.map((key) => (
                <KeyRow
                  key={`${key.provider} ${key.server} ${key.env_var ?? ''}`}
                  needsKey={data.providers.some((p) => p.name === key.provider && p.needs_key)}
                  providerKey={key}
                  onEdit={() => {
                    setNotice('');
                    setEditing(key);
                  }}
                  onRemove={() => {
                    setNotice('');
                    setRemoving(key);
                  }}
                />
              ))}
            </ul>
          ) : (
            <p className="m-0 text-xs text-fg-2">No provider has a key yet.</p>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <Btn
              kind="secondary"
              leadingIcon={Plus}
              size="sm"
              type="button"
              onClick={() => {
                setNotice('');
                setEditing('new');
              }}
            >
              Add a provider
            </Btn>
            <Btn busy={checking} kind="ghost" size="sm" type="button" onClick={() => void check()}>
              {checking ? 'Checking…' : 'Check the keychain'}
            </Btn>
            <span role="status" className="text-xs text-fg-2">
              {notice}
            </span>
          </div>
          {checkError ? (
            <p role="alert" className="m-0 break-words text-xs text-err">
              {checkError}
            </p>
          ) : null}
          <p className="m-0 text-xs text-fg-3">
            Check the keychain if a key is missing here, or if you changed one there yourself. The
            system can ask you for access.
          </p>
          <PlanSignIn
            data={data}
            onNotice={(next) => {
              setNotice(next);
              listRef.current?.focus();
            }}
          />
        </div>
      ) : (
        <p role="alert" className="m-0 text-xs text-err">
          The model providers failed to load: {queryErrorMessage(error)}
        </p>
      )}

      {data && editing ? (
        <ProviderKeyDialog
          data={data}
          returnFocusRef={listRef}
          target={
            editing === 'new' ? undefined : { provider: editing.provider, baseURL: editing.server }
          }
          onClose={() => setEditing(null)}
          onSaved={() => setNotice('The key is saved.')}
        />
      ) : null}
      {removing ? (
        <RemoveKeyDialog
          providerKey={removing}
          returnFocusRef={listRef}
          onClose={() => setRemoving(null)}
          onRemoved={() => setNotice('The key is removed.')}
        />
      ) : null}
    </SettingsSection>
  );
}

function KeyRow({
  needsKey,
  providerKey,
  onEdit,
  onRemove,
}: {
  needsKey: boolean;
  providerKey: AIProviderKey;
  onEdit: () => void;
  onRemove: () => void;
}) {
  const { api_key: key, chat, provider, semantic, server } = providerKey;
  const label = PROVIDER_LABELS[provider] ?? provider;
  const name = server ? `${label} key for ${server}` : `${label} key`;
  const uses = [...(chat ? ['AI model'] : []), ...(semantic ? ['Semantic search'] : [])];
  // A local server takes no key here, and the environment keeps its own.
  const editable = key.set ? key.source !== 'env' : needsKey || server !== '';

  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-2 px-3.5 py-2.5">
      <div className="flex min-w-0 flex-[1_1_240px] flex-col gap-0.5">
        <span className="flex flex-wrap items-baseline gap-x-2 text-[13px] font-medium text-fg">
          {label}
          {uses.length > 0 ? (
            <span className="text-[11px] font-normal text-fg-3">Used by {uses.join(', ')}</span>
          ) : null}
        </span>
        {server ? <span className="break-all font-mono text-[11px] text-fg-2">{server}</span> : null}
        <span className={`flex items-center gap-1 text-xs ${key.set || !needsKey ? 'text-fg-2' : 'text-warn'}`}>
          {key.source === 'env' ? <Lock aria-hidden="true" className="h-3 w-3 text-fg-3" /> : null}
          {key.set ? describeKey(providerKey) : needsKey ? 'No key' : 'No key needed'}
        </span>
      </div>
      {editable ? (
        <div className="flex gap-1.5">
          <Btn
            aria-label={`${key.set ? 'Replace' : 'Add'} ${name}`}
            kind="secondary"
            size="sm"
            type="button"
            onClick={onEdit}
          >
            {key.set ? 'Replace' : 'Add key'}
          </Btn>
          {key.set ? (
            <Btn aria-label={`Remove ${name}`} kind="ghost" size="sm" type="button" onClick={onRemove}>
              Remove
            </Btn>
          ) : null}
        </div>
      ) : null}
    </li>
  );
}
