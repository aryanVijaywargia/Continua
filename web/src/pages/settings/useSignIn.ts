import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { cancelAISignIn, startAISignIn, type AIProviders } from '../../api/client';
import { AI_PROVIDERS_KEY, AI_SETTINGS_KEY } from '../../components/ai/aiSetup';
import { queryErrorMessage } from '../traceDetail/queryError';

/**
 * The sign-in with one provider. The server waits for the browser to come back from the
 * provider, and useProviderKeys asks it for the outcome meanwhile. onSignedIn runs when a
 * sign-in that waited has worked. For a plan, the account can still be one without a plan to use.
 */
export function useSignIn(provider: string, data: AIProviders, onSignedIn: () => void) {
  const queryClient = useQueryClient();
  const [url, setURL] = useState('');
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState('');
  const state = data.sign_ins.find((signIn) => signIn.provider === provider);
  const pending = state?.pending ?? false;

  const waited = useRef(false);
  const signedIn = useRef(onSignedIn);
  signedIn.current = onSignedIn;
  const failed = Boolean(state?.error);
  useEffect(() => {
    if (waited.current && !pending) {
      setURL('');
      void queryClient.invalidateQueries({ queryKey: AI_SETTINGS_KEY });
      if (!failed) {
        signedIn.current();
      }
    }
    waited.current = pending;
  }, [failed, pending, queryClient]);

  const start = async () => {
    // A browser opens a tab only during the click, so the tab comes before its address.
    const tab = window.open('', '_blank');
    setStarting(true);
    setError('');
    try {
      const { authorize_url: address } = await startAISignIn(provider);
      setURL(address);
      if (tab) {
        tab.opener = null;
        tab.location.href = address;
      }
      await queryClient.invalidateQueries({ queryKey: AI_PROVIDERS_KEY });
    } catch (err) {
      tab?.close();
      setError(`The sign-in did not start: ${queryErrorMessage(err)}`);
    }
    setStarting(false);
  };

  const cancel = async () => {
    // The end of this attempt is no sign-in.
    waited.current = false;
    setURL('');
    try {
      queryClient.setQueryData(AI_PROVIDERS_KEY, await cancelAISignIn(provider));
    } catch (err) {
      setError(`The sign-in was not cancelled: ${queryErrorMessage(err)}`);
    }
  };

  return {
    cancel,
    error: error || (state?.error ? `The sign-in failed: ${state.error}` : ''),
    pending,
    start,
    starting,
    state,
    url,
  };
}
