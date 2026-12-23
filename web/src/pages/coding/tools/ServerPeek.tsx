import { Link } from 'react-router-dom';
import type { CodingClaim, CodingExtension } from '../../../api/coding';
import { RankedBars } from '../charts/RankedBars';
import { useModelColor } from '../home/useHomeChart';
import { Bar, Card, Dot, Label, SECOND_ACTION, Sentence, TEXT_LINK } from '../kit';
import { Stats } from '../sessions/SessionPeek';
import { Spark } from '../skills/UseList';
import { hasTimes, usesIn, type UseSlots } from '../skills/uses';
import { verdictOf } from '../skills/verdict';
import { periodTitle, useCodingView } from '../view';
import { modelName, PATHS, plural, proofPath, serverName, shortAge } from '../words';

const DOTS = { good: 'var(--ok)', look: 'var(--warn)', plain: 'var(--series-rest)' };

/** All that Continua knows about one server, beside the list. */
export function ServerPeek({
  claim,
  color,
  ever,
  server,
  slots,
}: {
  /** What the sessions show about its failures. */
  claim?: CodingClaim;
  color: string;
  /** The counts of all time. */
  ever?: CodingExtension;
  server: CodingExtension;
  slots: UseSlots;
}) {
  const { period } = useCodingView();
  const modelColor = useModelColor();
  const { last_used_at, listed_sessions, name, tools = [], used_by, used_sessions, uses } = server;
  const verdict = verdictOf(server, period, ever);
  const lastUse = last_used_at ?? ever?.last_used_at;
  const loaded = Math.max(listed_sessions, used_sessions);
  const idle = loaded - used_sessions;
  const write = (count: number) => count.toLocaleString('en-US');
  return (
    <Card label={`The server ${serverName(name)}`} className="!px-5 !pb-5 !pt-4">
      <div className="flex min-h-7 items-center gap-2.5">
        <Dot color={color} />
        <h2 className="m-0 min-w-0 truncate font-mono text-base font-semibold" title={name}>
          {serverName(name)}
        </h2>
        <span className="ml-auto shrink-0 text-xs text-fg-3">{periodTitle(period)}</span>
      </div>
      <Stats
        items={[
          ['Calls', write(uses)],
          ['Tools used', write(tools.filter(({ count }) => count > 0).length)],
          ['Last use', lastUse ? shortAge(lastUse, new Date()) : 'never'],
        ]}
      />

      <section
        aria-label="Is it worth its place?"
        className={`mt-4 rounded-[8px] border px-3 py-2.5 ${
          claim
            ? 'border-err-line bg-err-bg'
            : verdict.tone === 'look'
              ? 'border-line-strong bg-warn-bg'
              : 'border-line bg-soft'
        }`}
      >
        <h3 className="m-0 flex items-center gap-2 text-[13px] font-semibold">
          <Dot color={claim ? 'var(--alarm)' : DOTS[verdict.tone]} />
          {claim ? 'Fails often' : verdict.text}
        </h3>
        {claim ? (
          <p className="m-0 mt-1 leading-[1.5]">
            <Sentence>{claim.says}</Sentence>{' '}
            {claim.proof[0] ? (
              <Link to={proofPath(claim.proof[0])} className={TEXT_LINK}>
                Show the proof
              </Link>
            ) : null}
          </p>
        ) : null}
        <p className="m-0 mb-2 mt-1 leading-[1.5] text-fg-2">
          Loaded in {plural(loaded, 'session')}, used in {used_sessions}.
          {idle > 0 ? ` The other ${idle} carried its instructions for nothing.` : ''}
        </p>
        <Bar color="var(--ok)" share={used_sessions / Math.max(1, loaded)} />
        {verdict.tone === 'look' && ever?.uses === 0 ? (
          <Link to={PATHS.cleanUp} className={`mt-3 ${SECOND_ACTION}`}>
            Switch it off
          </Link>
        ) : null}
      </section>

      {uses > 0 && hasTimes([server]) ? (
        <section aria-label="Calls over time" className="mt-5">
          <Label as="h3">Calls over time</Label>
          <div className="mt-2">
            <Spark color={color} height={64} values={usesIn(server, slots)} />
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
              color,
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
          <RankedBars
            parts={used_by.map(({ agent, model, uses: own }) => ({
              id: `${agent} ${model}`,
              name: modelName(model),
              color: model ? modelColor(model) : undefined,
              value: own,
            }))}
            total={uses}
            write={write}
          />
        </section>
      ) : null}
    </Card>
  );
}
