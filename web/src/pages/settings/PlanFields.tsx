import { useState } from 'react';
import type { AISettings } from '../../api/client';
import { PlanUsage } from '../../components/ai/PlanUsage';
import { Btn } from '../../components/DebuggerKit';
import { Dialog } from '../../components/ui/Dialog';

const SEEN_KEY = 'continua-chatgpt-plan-seen';

/** Who pays for the model of the form, in place of the state of an API key. */
export function PlanState({ signedIn }: { signedIn: boolean }) {
  return (
    <div className="flex min-w-0 flex-col justify-center gap-1">
      {signedIn ? (
        <PlanUsage />
      ) : (
        <p className="m-0 text-xs text-warn">Sign in with ChatGPT under Model providers.</p>
      )}
    </div>
  );
}

/** Tells the user once that their requests now use their plan. */
export function PlanNotice({ settings }: { settings: AISettings }) {
  const [seen, setSeen] = useState(() => localStorage.getItem(SEEN_KEY) !== null);
  if (seen || settings.provider !== 'chatgpt' || !settings.model || !settings.api_key.set) {
    return null;
  }
  const close = () => {
    localStorage.setItem(SEEN_KEY, '1');
    setSeen(true);
  };
  return (
    <Dialog
      label="You're using your ChatGPT plan"
      overlayClassName="fixed inset-0 z-[90] flex items-center justify-center bg-black/40 p-4"
      className="w-full max-w-md rounded-[3px] border border-line-strong bg-panel text-fg shadow-2xl"
      onClose={close}
    >
      <h2 className="m-0 border-b border-line px-5 py-4 text-[15px] font-semibold">
        You&apos;re using your ChatGPT plan
      </h2>
      <div className="flex flex-col gap-3 px-5 py-4 text-[13px] text-fg-2">
        <p className="m-0">
          Eligible requests of the AI features use your ChatGPT plan or credits balance. They do not
          use an API key.
        </p>
        <PlanUsage />
        <Btn autoFocus className="self-end" kind="primary" type="button" onClick={close}>
          Got it
        </Btn>
      </div>
    </Dialog>
  );
}
