import { useEffect, useId, useState, useSyncExternalStore } from 'react';
import { useQuery } from '@tanstack/react-query';
import {
  clearApiKey,
  getApiKey,
  LOCAL_API_KEY_CHANGED_EVENT,
  setApiKey,
} from '../../api/client';
import { useRuntimeAuth } from '../../auth/runtime';
import { Btn } from '../../components/DebuggerKit';
import { apiKeyFormatError, maskApiKey } from '../../utils/apiKey';
import { projectsQuery } from './projectsQuery';
import { TextField } from './TextField';

function subscribeToApiKey(onChange: () => void): () => void {
  window.addEventListener(LOCAL_API_KEY_CHANGED_EVENT, onChange);
  return () => window.removeEventListener(LOCAL_API_KEY_CHANGED_EVENT, onChange);
}

/**
 * The Access section of Settings: the project API key this browser sends.
 * The shell replaces or clears a key the server rejects, and the new-key
 * dialog can activate a key, so the saved state follows the stored key.
 */
export function AccessSection() {
  const localMode = useRuntimeAuth().local_mode_enabled === true;
  const savedKey = useSyncExternalStore(subscribeToApiKey, getApiKey);
  const { data } = useQuery(projectsQuery);
  const [draft, setDraft] = useState(savedKey ?? '');
  const [error, setError] = useState<string | null>(null);
  const errorId = useId();

  useEffect(() => {
    setDraft(savedKey ?? '');
    setError(null);
  }, [savedKey]);

  const keyProject = data?.projects.find(
    (project) => project.id === data.authenticated_project_id
  );

  return (
    <div className="flex flex-col gap-3">
      {localMode ? (
        <p
          data-testid="local-mode-key-note"
          className="m-0 rounded-[3px] border border-warn-line bg-warn-bg px-3 py-2 text-[13px] text-fg"
        >
          Local mode is on. The server accepts requests from this computer without a
          key, so the console does not send a saved key.
        </p>
      ) : null}

      <p className="m-0 text-xs text-fg-2" aria-live="polite">
        {savedKey ? (
          <>
            Saved in this browser:{' '}
            <span className="font-mono text-fg">{maskApiKey(savedKey)}</span>
            {keyProject ? ` (${keyProject.name})` : null}
            {localMode ? '. Not used in local mode.' : null}
          </>
        ) : (
          'No key saved in this browser.'
        )}
      </p>

      <form
        noValidate
        className="flex flex-wrap items-end gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          const key = draft.trim();
          const formatError = apiKeyFormatError(key);
          if (formatError) {
            setError(formatError);
            return;
          }
          setApiKey(key);
        }}
      >
        <TextField
          label="Project API key"
          type="password"
          autoComplete="off"
          spellCheck={false}
          placeholder="pk_..."
          value={draft}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? errorId : undefined}
          onChange={(event) => {
            setDraft(event.target.value);
            setError(null);
          }}
        />
        <Btn kind="secondary" type="submit" disabled={draft.trim() === ''}>
          Save key
        </Btn>
        <Btn kind="ghost" type="button" disabled={!savedKey} onClick={clearApiKey}>
          Clear key
        </Btn>
      </form>

      {error ? (
        <p id={errorId} role="alert" className="m-0 text-xs text-err">
          {error}
        </p>
      ) : null}
    </div>
  );
}
