import { useId } from 'react';
import { Lock } from 'lucide-react';
import type { AIProviders, AISettings } from '../../api/client';
import { CHAT_KEY_ENV, describeKey, findKey, serverOf } from '../../components/ai/aiSetup';
import { Btn } from '../../components/DebuggerKit';

/**
 * The state of the key that a form's provider uses at baseURL, and the button that opens
 * ProviderKeyDialog. It shows nothing for a local server without a key.
 */
export function ProviderKeyField({
  baseURL,
  data,
  failed,
  provider,
  shared = false,
  onEdit,
}: {
  baseURL: string;
  /** The keys of all providers, or undefined while they load or after that failed. */
  data?: AIProviders;
  failed: boolean;
  provider: AISettings['providers'][number];
  /** The model uses CONTINUA_AI_API_KEY, which wins over the key of the provider. */
  shared?: boolean;
  onEdit: () => void;
}) {
  const labelId = useId();
  const key = data && findKey(data.keys, provider, baseURL);
  const perServer = provider.base_url === '';
  if (!shared && !key && !provider.needs_key && !perServer) {
    return null;
  }

  const readOnly = shared || key?.api_key.source === 'env';
  const needsServer = perServer && !readOnly && !serverOf(baseURL);
  let state = provider.needs_key ? 'No key yet.' : 'No key. This endpoint can work without one.';
  if (shared) {
    state = `Set by ${CHAT_KEY_ENV}`;
  } else if (key) {
    state = describeKey(key);
  } else if (needsServer) {
    state = 'Enter the base URL first: each server has a key of its own.';
  } else if (!data) {
    state = failed ? 'The state of the key failed to load.' : 'Loading…';
  }

  return (
    <div role="group" aria-labelledby={labelId} className="flex min-w-0 flex-col gap-1">
      <span id={labelId} className="inline-flex items-center gap-1 text-xs text-fg-2">
        API key
        {readOnly ? <Lock aria-hidden="true" className="h-3 w-3 text-fg-3" /> : null}
      </span>
      <div className="flex min-h-8 flex-wrap items-center gap-x-3 gap-y-1">
        <span className="min-w-0 break-words text-xs text-fg">{state}</span>
        {data && !readOnly && !needsServer ? (
          <Btn kind="secondary" size="sm" type="button" onClick={onEdit}>
            {key ? 'Replace key' : 'Add key'}
          </Btn>
        ) : null}
      </div>
    </div>
  );
}
