import { useEffect, useRef } from 'react';
import { Link } from 'react-router-dom';
import { RankedBars } from '../charts/RankedBars';
import { useModelColor } from '../home/useHomeChart';
import { Card, Label, SECOND_ACTION, Sentence, TEXT_LINK } from '../kit';
import { SessionsWith } from '../sessions/SessionsWith';
import { Spark } from '../skills/UseList';
import { CopyForAgent } from '../simple';
import { barsOfUsers, slotsOf, usesIn } from '../skills/uses';
import { fullName } from '../projectLook';
import { ageText, PATHS, plural, proofPath, serverName } from '../words';
import { ORIGIN_TEXT, repairPrompt, usedText, type Server } from './serverWords';

const COLOR = 'var(--series-1)';

/** All that Continua knows about one server, beside the list. */
export function ServerPeek({ isBeside, server }: { isBeside: boolean; server: Server }) {
  const Title = isBeside ? 'h2' : 'h1';
  const title = useRef<HTMLHeadingElement>(null);
  // On its own it takes the place of the list, so it begins at its top.
  useEffect(() => {
    if (isBeside) return;
    window.scrollTo(0, 0);
    title.current?.focus({ preventScroll: true });
  }, [isBeside]);
  const modelColor = useModelColor();
  const { claim, isIdle, row } = server;
  const {
    last_used_at,
    listed_sessions,
    name,
    origin,
    tools = [],
    used_by,
    used_sessions,
    uses,
  } = row;
  const idle = Math.max(listed_sessions, used_sessions) - used_sessions;
  const slots = slotsOf([row], 'all', undefined);
  const write = (count: number) => count.toLocaleString('en-US');
  return (
    <Card label={`The server ${serverName(name)}`} className="!px-5 !pb-5 !pt-4">
      <Title
        ref={title}
        tabIndex={-1}
        className="outline-none m-0 font-mono text-[13px] font-medium text-fg-2 [overflow-wrap:anywhere]"
      >
        {serverName(name)}
      </Title>
      <p className="m-0 mt-1.5 text-[21px] font-semibold leading-[1.3] tracking-[-0.015em]">
        {claim ? 'It fails often' : isIdle ? 'It was never used' : usedText(server)}
      </p>
      <div className="mt-1.5 max-w-[70ch] space-y-1 leading-[1.5] text-fg-2">
        {claim ? (
          <p className="m-0">
            {claim.repository ? `In ${fullName(claim.repository)}: ` : ''}
            <Sentence>{claim.says}</Sentence>{' '}
            {claim.proof[0] ? (
              <Link to={proofPath(claim.proof[0])} className={TEXT_LINK}>
                Show the proof
              </Link>
            ) : null}
          </p>
        ) : null}
        {isIdle ? (
          <p className="m-0">{`Your agent loaded it in ${plural(idle, 'session')} for nothing.`}</p>
        ) : idle > 0 && used_sessions > 0 ? (
          <p className="m-0">{`In the other ${plural(idle, 'session')}, your agent loaded it and did not need it.`}</p>
        ) : null}
        <p className="m-0">
          {origin ? ORIGIN_TEXT[origin] : 'Continua did not find who added it.'}
          {last_used_at ? ` Last used ${ageText(last_used_at, new Date())}.` : ''}
        </p>
      </div>
      {claim ? (
        <div className="mt-3.5">
          <CopyForAgent main label="Copy repair prompt" text={repairPrompt(server)} />
        </div>
      ) : isIdle ? (
        <Link to={PATHS.switchOff} className={`mt-3.5 ${SECOND_ACTION}`}>
          See what you can switch off
        </Link>
      ) : null}

      {uses > 0 ? (
        <section aria-label="Calls over time" className="mt-5">
          <Label as="h3">Calls over time</Label>
          <div className="mt-2">
            <Spark color={COLOR} height={64} values={usesIn(row, slots)} />
          </div>
          <div className="mt-1 flex justify-between text-[11px] text-fg-3">
            <span>{slots.slots[0]?.label}</span>
            <span>{slots.slots.at(-1)?.label}</span>
          </div>
        </section>
      ) : null}
      {tools.length > 0 ? (
        <section aria-label="Its tools" className="mt-4">
          <Label as="h3">Its tools</Label>
          <RankedBars
            parts={tools.map(({ count, value }) => ({
              id: value,
              name: value,
              color: COLOR,
              value: count,
            }))}
            total={uses}
            write={write}
          />
        </section>
      ) : null}
      {used_by.length > 0 ? (
        <section aria-label="Called by" className="mt-4">
          <Label as="h3">Called by</Label>
          <RankedBars parts={barsOfUsers(used_by, modelColor)} total={uses} write={write} />
        </section>
      ) : null}
      {uses > 0 ? <SessionsWith extension={row} /> : null}
    </Card>
  );
}
