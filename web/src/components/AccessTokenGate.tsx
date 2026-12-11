import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useId, useState, type ReactNode } from 'react';
import { onUnauthorized, setAccessToken } from '../api/client';
import { BrandMark } from './BrandMark';

type TokenPrompt = 'missing' | 'rejected';

/**
 * Renders the console until the server answers 401, then the access token
 * screen in its place. The console unmounts with it, so its queries and polls
 * stop until the user enters a token. A loopback server never answers 401.
 */
export function AccessTokenGate({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient();
  const [prompt, setPrompt] = useState<TokenPrompt | null>(null);

  useEffect(
    () => onUnauthorized((rejectedToken) => setPrompt(rejectedToken ? 'rejected' : 'missing')),
    []
  );

  if (prompt === null) {
    return <>{children}</>;
  }

  return (
    <AccessTokenScreen
      rejected={prompt === 'rejected'}
      onSubmit={(token) => {
        setAccessToken(token);
        // The cache holds the 401 answers; the console must ask again.
        queryClient.clear();
        setPrompt(null);
      }}
    />
  );
}

function AccessTokenScreen({
  onSubmit,
  rejected,
}: {
  onSubmit: (token: string) => void;
  rejected: boolean;
}) {
  const inputId = useId();
  const [draft, setDraft] = useState('');
  const token = draft.trim();

  return (
    <div className="console-theme flex min-h-screen items-center justify-center bg-ground px-4 text-fg">
      <form
        className="flex w-full max-w-[420px] flex-col gap-4 rounded-[3px] border border-line-strong bg-panel p-6"
        onSubmit={(event) => {
          event.preventDefault();
          if (token) {
            onSubmit(token);
          }
        }}
      >
        <div className="flex items-center gap-2">
          <BrandMark />
          <span className="font-condensed text-lg font-semibold tracking-[-0.01em]">Continua</span>
        </div>
        <div className="flex flex-col gap-1.5">
          <h1 className="m-0 font-condensed text-[22px] font-semibold">Enter access token</h1>
          <p className="m-0 text-[13px] text-fg-2">
            This server needs the value of <code className="font-mono">CONTINUA_AUTH_TOKEN</code>.
            The console keeps it in this browser tab until you close the tab.
          </p>
        </div>
        {rejected ? (
          <p
            role="alert"
            className="m-0 rounded-[3px] border border-err-line bg-err-bg px-2.5 py-2 text-[13px] text-err"
          >
            The server did not accept that token.
          </p>
        ) : null}
        <div className="flex flex-col gap-1.5">
          <label htmlFor={inputId} className="text-xs font-medium text-fg-2">
            Access token
          </label>
          <input
            id={inputId}
            type="password"
            autoComplete="off"
            autoFocus
            value={draft}
            onChange={(event) => setDraft(event.target.value)}
            className="rounded-[3px] border border-line-strong bg-ground px-[9px] py-[7px] font-mono text-[13px] text-fg"
          />
        </div>
        <button
          type="submit"
          disabled={!token}
          className="rounded-[3px] bg-fg px-3 py-1.5 text-[13px] font-medium text-ground hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-50"
        >
          Continue
        </button>
      </form>
    </div>
  );
}
