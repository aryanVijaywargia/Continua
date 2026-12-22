import { useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { signOutAIProvider, type AIProviders } from '../../api/client';
import { AI_PROVIDERS_KEY, AI_SETTINGS_KEY } from '../../components/ai/aiSetup';
import { ManageUsageLink } from '../../components/ai/PlanUsage';
import { Btn } from '../../components/DebuggerKit';
import { queryErrorMessage } from '../traceDetail/queryError';
import { SignInWaiting } from './SignInWaiting';
import { PLAN_MODELS_KEY } from './usePlanModels';
import { useSignIn } from './useSignIn';

const PROVIDER = 'chatgpt';

/**
 * The sign-in with a ChatGPT plan. Its words and its button follow
 * https://developers.openai.com/siwc/ui-ux-guidelines.
 */
export function PlanSignIn({
  data,
  onNotice,
}: {
  data: AIProviders;
  /** Takes what the user must know after a change. The control that made it can be gone. */
  onNotice: (notice: string) => void;
}) {
  const queryClient = useQueryClient();
  const signIn = useSignIn(PROVIDER, data, () => {
    void queryClient.resetQueries({ queryKey: PLAN_MODELS_KEY });
    if (signIn.state?.state === 'signed_in') {
      onNotice(
        'You are signed in. To use your plan, choose ChatGPT plan as the provider of the AI model.'
      );
    }
  });
  const [signingOut, setSigningOut] = useState(false);
  const [signOutError, setSignOutError] = useState('');
  const { state } = signIn;
  if (!state?.state) {
    return null;
  }

  const signOut = async () => {
    setSigningOut(true);
    setSignOutError('');
    try {
      const { revoked } = await signOutAIProvider(PROVIDER);
      onNotice(
        revoked
          ? 'You are signed out.'
          : 'You are signed out here, but OpenAI did not confirm it. Remove Continua in the settings of ChatGPT too.'
      );
      void queryClient.resetQueries({ queryKey: PLAN_MODELS_KEY });
      void queryClient.invalidateQueries({ queryKey: AI_PROVIDERS_KEY });
      void queryClient.invalidateQueries({ queryKey: AI_SETTINGS_KEY });
    } catch (err) {
      setSignOutError(`The sign-out failed: ${queryErrorMessage(err)}`);
    }
    setSigningOut(false);
  };

  const signedOut = state.state === 'signed_out';
  const error = signIn.error || signOutError;
  const button = data.sign_in_here ? (
    // OpenAI allows this button in black or in white only, so it is no Btn.
    <button
      id={signIn.startId}
      type="button"
      aria-disabled={signIn.starting || undefined}
      className="inline-flex h-7 items-center rounded-md bg-black px-2.5 text-xs font-medium text-white hover:opacity-90 aria-disabled:opacity-50 dark:bg-white dark:text-black"
      data-oai-siwc-button=""
      onClick={signIn.starting ? undefined : () => void signIn.start()}
    >
      Continue with ChatGPT
    </button>
  ) : null;

  return (
    <section
      aria-label="ChatGPT plan"
      className="flex flex-col gap-2 rounded-[3px] border border-line-strong bg-panel px-3.5 py-2.5"
    >
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="flex min-w-0 flex-[1_1_240px] flex-col gap-0.5 text-xs text-fg-2">
          <h3 className="m-0 text-[13px] font-medium text-fg">
            {signedOut ? 'Use your ChatGPT plan' : 'ChatGPT plan'}
          </h3>
          {signedOut ? (
            <span>
              Eligible requests use your ChatGPT plan or credits balance, and no API key.
              {data.sign_in_here
                ? ''
                : ' The sign-in needs a browser on the machine of the Continua server. Use an API key here.'}
            </span>
          ) : (
            <>
              <span className={`break-words ${state.state === 'signed_in' ? '' : 'text-warn'}`}>
                {state.state === 'signed_in' ? 'Signed in' : state.message}
                {state.email ? <span className="text-fg-2"> · {state.email}</span> : null}
              </span>
              {state.state === 'signed_in' ? <ManageUsageLink /> : null}
            </>
          )}
        </div>
        {signIn.pending ? null : (
          <div className="flex flex-wrap items-center gap-1.5">
            {state.state === 'signed_in' ? null : button}
            {data.sign_in_here && state.registered && (signedOut || state.state === 'expired') ? (
              <Btn
                busy={signIn.starting}
                kind="ghost"
                size="sm"
                type="button"
                onClick={() => void signIn.start(true)}
              >
                Use another account
              </Btn>
            ) : null}
            {signedOut ? null : (
              <Btn busy={signingOut} kind="ghost" size="sm" type="button" onClick={() => void signOut()}>
                {signingOut ? 'Signing out…' : 'Sign out'}
              </Btn>
            )}
          </div>
        )}
      </div>
      {signIn.pending ? <SignInWaiting url={signIn.url} onCancel={() => void signIn.cancel()} /> : null}
      {error ? (
        <p role="alert" className="m-0 break-words text-xs text-err">
          {error}
        </p>
      ) : null}
    </section>
  );
}
