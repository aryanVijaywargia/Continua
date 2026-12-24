/** The line or the skill that a suggestion asks for, when somebody has to write it first: the person's agent can. */

import { useEffect, useState, type ReactNode } from 'react';
import type { CodingClaim, CodingRepair } from '../../../api/coding';
import { QUIET_ACTION } from '../kit';
import { useChangeRepair, useRefreshClaims } from '../queries';
import { CopyForAgent } from '../simple';
import { AGENT_NAMES } from '../words';
import { ConnectLink } from '../work/ConnectHelper';
import { priceOf, useHelper } from '../work/helper';
import { RepairButton, RepairPanel } from '../work/Repair';
import { useWorkFor } from '../work/repairs';
import { Decide } from './Decide';
import type { Suggestion } from './useSuggestions';

export function WriteLine({
  claim: { can_write, id, kind },
  prompt,
  reasons,
}: {
  claim: CodingClaim;
  /** The same work in words, for another agent. */
  prompt: string;
  reasons: Suggestion['reasons'];
}) {
  const { helper, isReady, name } = useHelper();
  const repair = useWorkFor(id);
  const refresh = useRefreshClaims();
  const isDone = repair?.state === 'ready';
  // The claim has the line only when it is read again.
  const [isLate, setIsLate] = useState(false);
  useEffect(() => {
    if (!isDone) return;
    let isGone = false;
    void refresh().then(() => {
      if (!isGone) setIsLate(true);
    });
    return () => {
      isGone = true;
      setIsLate(false);
    };
  }, [isDone, refresh]);
  if (repair) {
    return (
      <>
        {isDone && isLate ? (
          <div role="status" className="mt-4 max-w-[76ch] leading-[1.5] text-fg-2">
            {AGENT_NAMES[repair.agent]} wrote a line, but Continua can’t show it here. Perhaps the
            problem has another cause now.{' '}
            <button type="button" className={QUIET_ACTION} onClick={() => void refresh()}>
              Look again
            </button>{' '}
            <DiscardLine id={repair.id} />
          </div>
        ) : isDone ? (
          <p role="status" className="m-0 mt-4 text-fg-2">
            {AGENT_NAMES[repair.agent]} is done. Loading the line…
          </p>
        ) : (
          <RepairPanel canRetry={Boolean(can_write)} repair={repair}>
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
          {name} reads the project and what{' '}
          {kind === 'failing_command' ? 'the command said. It can’t run commands' : 'the hook said'}
          . You see the line before it is added. {priceOf(helper)}
        </Small>
      ) : null}
    </>
  );
}

/** The same for a skill. The agent makes a file, which has its own yes and way back. */
export function WriteSkill({
  children,
  claim: { can_write, id },
  reasons,
}: {
  /** What the person can do without that agent. */
  children: (isMain: boolean) => ReactNode;
  claim: CodingClaim;
  reasons: Suggestion['reasons'];
}) {
  const { helper, isReady, name } = useHelper();
  const repair = useWorkFor(id);
  if (repair) {
    return (
      <>
        <RepairPanel canRetry={Boolean(can_write)} repair={repair}>
          {children(false)}
        </RepairPanel>
        <Decide canApply={false} reasons={reasons} />
      </>
    );
  }
  const canStart = Boolean(can_write && helper && isReady);
  return (
    <>
      <Decide canApply={false} reasons={reasons}>
        {canStart ? (
          <RepairButton main claim={id} kind="new_skill" label={`Let ${name} write the skill`} />
        ) : null}
        {children(!canStart)}
        {can_write && helper && !isReady ? <ConnectLink helper={helper} /> : null}
      </Decide>
      {canStart && helper ? (
        <Small>
          {name} reads the project and what was done in up to three of these sessions. You see the
          file before it is saved. {priceOf(helper)}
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
  return (
    <div className="mt-2.5 max-w-[76ch] leading-[1.5] text-fg-2">
      {AGENT_NAMES[agent]} wrote this line. Read it before you add it, because your agent follows it
      in each session. {says} <DiscardLine id={id} />
    </div>
  );
}

function DiscardLine({ id }: { id: string }) {
  const change = useChangeRepair(id);
  return (
    <>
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
    </>
  );
}
