import { useId, useState, type FormEvent, type ReactNode, type RefObject } from 'react';
import { ApiError, type AIProviderKey, type AIProviders } from '../../api/client';
import {
  BASE_URL_EXAMPLES,
  findKey,
  PROVIDER_LABELS,
  serverOf,
  useTypedKey,
} from '../../components/ai/aiSetup';
import { Btn } from '../../components/DebuggerKit';
import { Dialog } from '../../components/ui/Dialog';
import { queryErrorMessage } from '../traceDetail/queryError';
import { Field } from './AIControls';
import { SignInWaiting } from './SignInWaiting';
import { useSetProviderKey } from './useProviderKeys';
import { useSignIn } from './useSignIn';

/** While busy, it stays open: a request that the server already has would go on without it. */
function KeyDialog({
  busy,
  children,
  describedBy,
  returnFocusRef,
  title,
  onClose,
}: {
  busy: boolean;
  children: ReactNode;
  describedBy: string;
  returnFocusRef?: RefObject<HTMLElement>;
  title: string;
  onClose: () => void;
}) {
  return (
    <Dialog
      describedBy={describedBy}
      label={title}
      overlayClassName="fixed inset-0 z-[90] flex items-center justify-center bg-black/40 p-4"
      className="max-h-full w-full max-w-md overflow-y-auto rounded-[3px] border border-line-strong bg-panel text-fg shadow-2xl"
      returnFocusRef={returnFocusRef}
      onClose={() => {
        if (!busy) {
          onClose();
        }
      }}
    >
      <h2 className="m-0 border-b border-line px-5 py-4 text-[15px] font-semibold">{title}</h2>
      {children}
    </Dialog>
  );
}

function KeyError({ children }: { children: ReactNode }) {
  return children ? (
    <p role="alert" className="m-0 break-words text-xs text-err">
      {children}
    </p>
  ) : null;
}

/** The providers that can take one more key. Without a base URL, findKey finds the key of all servers. */
function addable({ keys, providers }: AIProviders) {
  return providers.filter(
    (p) => (p.needs_key || p.base_url === '') && !findKey(keys, p, '')
  );
}

/**
 * Takes the API key of one provider and stores it: the only place where the user types a key.
 * With a target, the key is for that provider and server; without one, the user chooses.
 */
export function ProviderKeyDialog({
  data,
  returnFocusRef,
  target,
  onClose,
  onSaved,
}: {
  data: AIProviders;
  returnFocusRef?: RefObject<HTMLElement>;
  target?: { provider: string; baseURL: string };
  onClose: () => void;
  onSaved: () => void;
}) {
  const textId = useId();
  const [name, setName] = useState(target?.provider ?? '');
  const [baseURL, setBaseURL] = useState(target?.baseURL ?? '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const setProviderKey = useSetProviderKey();

  const provider = data.providers.find((p) => p.name === name);
  const perServer = provider?.base_url === '';
  // The key lives only in this state until Save sends it; the server never returns it.
  const [apiKey, setApiKey] = useTypedKey(baseURL, perServer);
  const label = PROVIDER_LABELS[name] ?? name;
  const replaces = provider && findKey(data.keys, provider, baseURL);
  const signIn = useSignIn(name, data, () => {
    onSaved();
    onClose();
  });
  const close = () => {
    if (signIn.pending) {
      void signIn.cancel();
    }
    onClose();
  };

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (busy || !apiKey.trim()) {
      return;
    }
    setBusy(true);
    setError('');
    try {
      await setProviderKey(name, {
        api_key: apiKey.trim(),
        ...(perServer ? { base_url: baseURL.trim() } : {}),
      });
      onSaved();
      onClose();
    } catch (err) {
      setError(
        err instanceof ApiError && err.code === 'set_by_env'
          ? 'An environment variable on the server sets the key of this provider.'
          : `Saving the key failed: ${queryErrorMessage(err)}`
      );
      setBusy(false);
    }
  };

  return (
    <KeyDialog
      busy={busy}
      describedBy={textId}
      returnFocusRef={returnFocusRef}
      title={target ? `${replaces ? 'Replace' : 'Add'} the ${label} key` : 'Add a provider'}
      onClose={close}
    >
      <form className="flex flex-col gap-3 px-5 py-4" onSubmit={(event) => void save(event)}>
        <p id={textId} className="m-0 text-xs text-fg-2">
          The key goes to the OS keychain, or to credentials.json where there is none. Saving it
          sends nothing to the provider.
        </p>
        {target ? null : (
          <Field label="Provider">
            {(control) => (
              <select
                {...control}
                autoFocus
                disabled={busy || signIn.pending}
                required
                value={name}
                onChange={(event) => {
                  setName(event.target.value);
                  setBaseURL('');
                  setApiKey('');
                }}
              >
                <option value="">Choose a provider</option>
                {addable(data).map((p) => (
                  <option key={p.name} value={p.name}>
                    {PROVIDER_LABELS[p.name] ?? p.name}
                  </option>
                ))}
              </select>
            )}
          </Field>
        )}
        {perServer ? (
          target ? (
            <p className="m-0 break-words text-xs text-fg-2">
              For <span className="font-mono text-fg">{serverOf(baseURL)}</span>
            </p>
          ) : (
            <Field label="Base URL" note={`Example: ${BASE_URL_EXAMPLES[name]}`}>
              {(control) => (
                <input
                  {...control}
                  readOnly={busy}
                  required
                  spellCheck={false}
                  value={baseURL}
                  onChange={(event) => setBaseURL(event.target.value)}
                />
              )}
            </Field>
          )
        ) : null}
        {provider && signIn.pending ? <SignInWaiting url={signIn.url} /> : null}
        {provider && !signIn.pending ? (
          <Field
            label="API key"
            note={replaces ? 'It takes the place of the saved key.' : undefined}
          >
            {(control) => (
              <input
                {...control}
                autoFocus={target !== undefined}
                // Keep password managers from offering to save or fill the key.
                autoComplete="new-password"
                data-1p-ignore="true"
                data-lpignore="true"
                readOnly={busy}
                required
                spellCheck={false}
                type="password"
                value={apiKey}
                onChange={(event) => setApiKey(event.target.value)}
              />
            )}
          </Field>
        ) : null}
        {provider?.sign_in === 'key' && data.sign_in_here && !signIn.pending ? (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-2">
            <Btn
              id={signIn.startId}
              busy={signIn.starting || busy}
              kind="secondary"
              size="sm"
              type="button"
              onClick={() => void signIn.start()}
            >
              Sign in with {label}
            </Btn>
            {label} then makes a key for Continua.
          </div>
        ) : null}
        <KeyError>{error || signIn.error}</KeyError>
        <div className="flex justify-end gap-2 pt-1">
          <Btn disabled={busy} kind="secondary" type="button" onClick={close}>
            Cancel
          </Btn>
          <Btn busy={busy} disabled={!apiKey.trim() || signIn.pending} kind="primary" type="submit">
            {busy ? 'Saving…' : 'Save key'}
          </Btn>
        </div>
      </form>
    </KeyDialog>
  );
}

/** Asks before it removes a stored key. */
export function RemoveKeyDialog({
  providerKey,
  returnFocusRef,
  onClose,
  onRemoved,
}: {
  providerKey: AIProviderKey;
  returnFocusRef: RefObject<HTMLElement>;
  onClose: () => void;
  onRemoved: () => void;
}) {
  const textId = useId();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const setProviderKey = useSetProviderKey();
  const label = PROVIDER_LABELS[providerKey.provider] ?? providerKey.provider;
  const users = [
    ...(providerKey.chat ? ['The AI model'] : []),
    ...(providerKey.semantic ? ['Semantic search'] : []),
  ];

  const remove = async () => {
    setBusy(true);
    setError('');
    try {
      await setProviderKey(providerKey.provider, {
        api_key: '',
        ...(providerKey.server ? { base_url: providerKey.server } : {}),
      });
      onRemoved();
      onClose();
    } catch (err) {
      setError(`Removing the key failed: ${queryErrorMessage(err)}`);
      setBusy(false);
    }
  };

  return (
    <KeyDialog
      busy={busy}
      describedBy={textId}
      returnFocusRef={returnFocusRef}
      title={`Remove the ${label} key?`}
      onClose={onClose}
    >
      <div className="flex flex-col gap-3 px-5 py-4">
        <div id={textId} className="flex flex-col gap-1.5 text-[13px] text-fg-2">
          <p className="m-0">
            Continua deletes the key
            {providerKey.server ? (
              <>
                {' '}
                for <span className="break-all font-mono text-fg">{providerKey.server}</span>
              </>
            ) : null}{' '}
            from {providerKey.api_key.source === 'file' ? 'credentials.json' : 'the OS keychain'}.
            The provider still accepts it until you revoke it there.
          </p>
          {users.map((user) => (
            <p key={user} className="m-0">
              {user} uses this key and can fail without it.
            </p>
          ))}
        </div>
        <KeyError>{error}</KeyError>
        <div className="flex justify-end gap-2 pt-1">
          <Btn autoFocus disabled={busy} kind="secondary" type="button" onClick={onClose}>
            Cancel
          </Btn>
          <Btn busy={busy} kind="primary" type="button" onClick={() => void remove()}>
            {busy ? 'Removing…' : 'Remove key'}
          </Btn>
        </div>
      </div>
    </KeyDialog>
  );
}
