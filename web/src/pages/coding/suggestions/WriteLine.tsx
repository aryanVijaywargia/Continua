/** The line that a suggestion asks for, when somebody has to write it first: the person's agent can. */

import { useEffect, type ReactNode } from 'react';
import type { CodingClaim, CodingRepair } from '../../../api/coding';
import { QUIET_ACTION } from '../kit';
import { useChangeRepair, useRefreshClaims } from '../queries';
import { CopyForAgent } from '../simple';
import { AGENT_NAMES } from '../words';
import { ConnectLink } from '../work/ConnectHelper';
import { priceOf, useHelper } from '../work/helper';
import { RepairButton, RepairPanel } from '../work/Repair';
import { useLineOf } from '../work/repairs';
import { Decide } from './Decide';
import type { Suggestion } from './useSuggestions';

export function WriteLine({
  claim: { can_write, id },
  prompt,
  reasons,
}: {
  claim: CodingClaim;
  /** The same work in words, for another agent. */
  prompt: string;
  reasons: Suggestion['reasons'];
}) {
  const { helper, isReady, name } = useHelper();
  const repair = useLineOf(id);
  const refresh = useRefreshClaims();
  const isDone = repair?.state === 'ready';
  // The claim has the line only when it is read again.
  useEffect(() => {
    if (isDone) refresh();
  }, [isDone, refresh]);
  if (repair) {
    return (
      <>
        {isDone ? (
          <p role="status" className="m-0 mt-4 text-fg-2">
            {AGENT_NAMES[repair.agent]} is done. Loading the line…
          </p>
        ) : (
          <RepairPanel repair={repair}>
            <CopyForAgent quiet text={prompt} />
          </RepairPanel>
        )}
        <Decide reasons={reasons} />
      </>
    );
  }
  const canStart = Boolean(can_write && helper && isReady);
  return (
    <>
      <Decide reasons={reasons}>
        {canStart ? (
          <RepairButton main claim={id} kind="line" label={`Let ${name} write the line`} />
        ) : null}
        <CopyForAgent main={!canStart} text={prompt} />
        {can_write && helper && !isReady ? <ConnectLink helper={helper} /> : null}
      </Decide>
      {canStart && helper ? (
        <Small>
          {name} reads the project and what the hook said. You see the line before it is added.{' '}
          {priceOf(helper)}
        </Small>
      ) : null}
    </>
  );
}

const Small = ({ children }: { children: ReactNode }) => (
  <p className="m-0 mt-2 max-w-[76ch] text-xs leading-[1.5] text-fg-3">{children}</p>
);

/** Who wrote the line that the person looks at, and the way to get rid of it. */
export function WrittenBy({ repair: { agent, id, says } }: { repair: CodingRepair }) {
  const change = useChangeRepair(id);
  return (
    <div className="mt-2.5 max-w-[76ch] leading-[1.5] text-fg-2">
      {AGENT_NAMES[agent]} wrote this line. {says}{' '}
      <button
        type="button"
        disabled={change.isPending}
        className={QUIET_ACTION}
        onClick={() => change.mutate({ action: 'discard' })}
      >
        Discard the line
      </button>
      {change.isError ? (
        <p role="alert" className="m-0 mt-1 text-xs text-err">
          {change.error.message}
        </p>
      ) : null}
    </div>
  );
}
