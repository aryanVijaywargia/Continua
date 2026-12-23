import { useState } from 'react';
import type { CodingHelper } from '../../../api/coding';
import { Dialog } from '../../../components/ui/Dialog';
import { Action, Code, HERO, QUIET_ACTION, SECOND_ACTION } from '../kit';
import { useCodingHelpers, useSetHelperKey } from '../queries';
import { AGENT_NAMES } from '../words';

/** Opens the two ways to let Continua start the agent. */
export function ConnectLink({ helper }: { helper: CodingHelper }) {
  const [isOpen, setIsOpen] = useState(false);
  return (
    <>
      <button type="button" className={QUIET_ACTION} onClick={() => setIsOpen(true)}>
        Do it here instead
      </button>
      {isOpen ? <ConnectHelper helper={helper} onClose={() => setIsOpen(false)} /> : null}
    </>
  );
}

/** The person signs in with the agent itself, or gives Continua an API key for it. */
export function ConnectHelper({ helper, onClose }: { helper: CodingHelper; onClose: () => void }) {
  const name = AGENT_NAMES[helper.agent];
  const helpers = useCodingHelpers();
  const [checked, setChecked] = useState(false);
  const isMissing = helper.state === 'missing';
  const title = isMissing ? `${name} is not on this computer` : `Let ${name} do it here`;
  return (
    <Dialog
      label={title}
      onClose={onClose}
      closeOnBackdrop
      overlayClassName="app-overlay-enter fixed inset-0 z-[80] flex items-center justify-center bg-black/55 p-4"
      className="logbook w-full max-w-lg rounded-[10px] border border-line-strong !bg-raised px-5 pb-5 pt-[18px] shadow-[0_16px_40px_rgba(0,0,0,.35)]"
    >
      <h2 className={HERO}>{title}</h2>
      {isMissing ? (
        <p className="m-0 mt-2 leading-[1.5] text-fg-2">
          Continua starts the {name} that you have. Install it first, or copy the prompt for another
          agent.
        </p>
      ) : (
        <>
          <p className="m-0 mt-2 leading-[1.5] text-fg-2">
            Continua starts the {name} on this computer. It shows you each change before it is
            saved.
          </p>
          <h3 className="m-0 mt-4 font-medium">With your plan</h3>
          <p className="m-0 mt-0.5 leading-[1.5] text-fg-2">
            Run <Code>claude</Code> in a terminal and sign in. Continua does not see your password.
          </p>
          <h3 className="m-0 mt-4 font-medium">Or with an API key</h3>
          <KeyForm helper={helper} onSaved={onClose} />
        </>
      )}
      <div className="mt-5 flex flex-wrap items-center justify-end gap-2">
        {checked && !helpers.isFetching && helper.state !== 'ready' ? (
          <span role="status" className="mr-auto text-xs text-fg-2">
            {isMissing ? 'Not found yet.' : 'Not signed in yet.'}
          </span>
        ) : null}
        <button type="button" className={SECOND_ACTION} onClick={onClose}>
          Close
        </button>
        <Action
          busy={helpers.isFetching}
          onClick={() => {
            void helpers.refetch().then(({ data }) => {
              setChecked(true);
              if (data?.helpers.some(({ state }) => state === 'ready')) onClose();
            });
          }}
        >
          {isMissing ? 'Look again' : 'I signed in'}
        </Action>
      </div>
    </Dialog>
  );
}

export function KeyForm({ helper, onSaved }: { helper: CodingHelper; onSaved?: () => void }) {
  const [key, setKey] = useState('');
  const save = useSetHelperKey();
  return (
    <form
      className="mt-1"
      onSubmit={(event) => {
        event.preventDefault();
        if (key.trim() && !save.isPending) {
          save.mutate(
            { agent: helper.agent, key: key.trim() },
            {
              onSuccess: () => {
                setKey('');
                onSaved?.();
              },
            }
          );
        }
      }}
    >
      <p className="m-0 leading-[1.5] text-fg-2">
        Each run then costs money. The key stays on this computer, in its keychain when it has one.
      </p>
      <div className="mt-2 flex flex-wrap gap-2">
        <input
          type="password"
          autoComplete="off"
          spellCheck={false}
          aria-label="API key of Anthropic"
          placeholder="sk-ant-…"
          value={key}
          onChange={(event) => setKey(event.target.value)}
          className="h-[30px] min-w-0 flex-[1_1_220px] rounded-[6px] border border-line-strong bg-panel px-2.5 font-mono text-xs text-fg max-md:h-10"
        />
        <Action type="submit" busy={save.isPending || key.trim() === ''}>
          Save the key
        </Action>
      </div>
      {save.isError ? (
        <p role="alert" className="m-0 mt-2 text-xs text-err">
          {save.error.message}
        </p>
      ) : null}
    </form>
  );
}
