import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingClaim } from '../../../api/coding';
import { ReasonForm } from '../findings/ReasonForm';
import { Action, Code, QUIET_ACTION, TEXT_LINK } from '../kit';
import { useDecideCodingFindings } from '../queries';
import { AGENT_NAMES, findingPath, findingTitle, plural, proofPath, skillPath } from '../words';
import { Body, Draft, Part } from './parts';
import type { Reason, Suggestion } from './useSuggestions';

/** So many are there at once. The others come with a click. */
const SHOWN = 6;

/** A suggestion that several things ask for: the change once, and below it all of them. */
export function GroupBody({ suggestion: { claim, reasons } }: { suggestion: Suggestion }) {
  if (claim.kind === 'unused_extension') {
    return <UnusedExtensions claim={claim} reasons={reasons} />;
  }
  const findings = reasons.flatMap(({ finding }) => finding ?? []);
  return (
    <>
      <Body change={<Draft file={claim.where}>+ {claim.change}</Draft>}>
        <Part title="What Continua saw">
          {claim.kind === 'unmarked_failures'
            ? 'The output of these checks shows a failure, but the agent got no error with it, so it can miss it and go on. '
            : ''}
          One change is good for all {reasons.length}. Open one to see its proof, or to make a skill
          or an eval from it.
        </Part>
      </Body>
      <Rows
        name="the ones of this change"
        rows={reasons.map(({ about, finding, id }) => (
          <li key={id} className="border-b border-line py-2 leading-[1.45]">
            {finding ? (
              <Link to={findingPath(finding.id)} className="break-words hover:underline">
                {findingTitle(finding)}
              </Link>
            ) : (
              <Code>{about}</Code>
            )}
          </li>
        ))}
      />
      {findings.length > 0 ? <Decide ids={findings.map(({ id }) => id)} /> : null}
    </>
  );
}

/** One decision for all findings of the change. */
function Decide({ ids }: { ids: readonly string[] }) {
  const [asking, setAsking] = useState(false);
  const decide = useDecideCodingFindings(ids);
  return (
    <div className="mt-5">
      {asking ? (
        <div className="max-w-[480px]">
          <ReasonForm
            busy={decide.isPending}
            label="Why is this not useful?"
            onCancel={() => setAsking(false)}
            onSave={(reason) => decide.mutate({ state: 'rejected', reason })}
          />
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          <Action busy={decide.isPending} onClick={() => decide.mutate({ state: 'applied' })}>
            I applied this
          </Action>
          <span className="min-w-0 flex-[1_1_240px] text-[13px] leading-[1.45] text-fg-3">
            Continua then compares the runs before and after it.
          </span>
          <button type="button" className={QUIET_ACTION} onClick={() => setAsking(true)}>
            Dismiss
          </button>
        </div>
      )}
      {decide.isError ? (
        <p role="alert" className="m-0 mt-2 text-[13px] text-err">
          {decide.error.message}
        </p>
      ) : null}
    </div>
  );
}

const OWN_SKILLS = 'Skills that are not from a plugin';
const SERVERS = 'MCP servers';

/** The plugin of a skill is in its name, before the first colon. */
function sourceOf({ extension }: Reason): string {
  if (extension?.kind === 'mcp_server') return SERVERS;
  const [plugin, ...rest] = (extension?.name ?? '').split(':');
  return rest.length > 0 ? `Plugin ${plugin}` : OWN_SKILLS;
}

function UnusedExtensions({
  claim: { agent, proof },
  reasons,
}: {
  claim: CodingClaim;
  reasons: readonly Reason[];
}) {
  const sources = new Map<string, string[]>();
  for (const reason of reasons) {
    if (!reason.extension) continue;
    const source = sourceOf(reason);
    sources.set(source, [...(sources.get(source) ?? []), reason.extension.name]);
  }
  const rows = [...sources].sort(([, a], [, b]) => b.length - a.length);
  const hasPlugins = rows.some(([source]) => source !== SERVERS && source !== OWN_SKILLS);
  return (
    <>
      <Body
        change={
          <Part title="What would help">
            Switch off what you no longer need.
            {hasPlugins
              ? ' A plugin goes off as a whole, so look first if you use another part of it.'
              : ''}
          </Part>
        }
      >
        <Part title="What Continua saw">
          {AGENT_NAMES[agent]} had each of these in many sessions, and no session used it.{' '}
          {proof[0] ? (
            <Link to={proofPath(proof[0])} className={TEXT_LINK}>
              Show the newest one
            </Link>
          ) : null}
        </Part>
      </Body>
      <Rows
        name="the places they come from"
        rows={rows.map(([source, names]) => (
          <li
            key={source}
            className="flex flex-wrap gap-x-6 gap-y-0.5 border-b border-line py-2 leading-[1.5]"
          >
            <span className="w-[240px] min-w-0">
              <span className="block break-words font-semibold">{source}</span>
              <span className="block text-[12.5px] text-fg-3">
                {plural(names.length, source === SERVERS ? 'server' : 'skill')}
              </span>
            </span>
            <span className="min-w-0 flex-[1_1_300px] font-mono text-[12.5px] [overflow-wrap:anywhere]">
              {[...names].sort().map((name, index) => (
                <span key={name}>
                  {index > 0 ? ', ' : ''}
                  {source === SERVERS ? (
                    name
                  ) : (
                    <Link to={skillPath(name)} className="hover:underline">
                      {source === OWN_SKILLS ? name : name.slice(name.indexOf(':') + 1)}
                    </Link>
                  )}
                </span>
              ))}
            </span>
          </li>
        ))}
      />
    </>
  );
}

function Rows({ name, rows }: { name: string; rows: readonly ReactNode[] }) {
  const [all, setAll] = useState(false);
  // One more row takes no more room than the button.
  const shown = all || rows.length <= SHOWN + 1 ? rows : rows.slice(0, SHOWN);
  return (
    <>
      <ul className="m-0 mt-5 list-none border-t border-line p-0">{shown}</ul>
      {shown.length < rows.length ? (
        <button
          type="button"
          aria-label={`Show all ${rows.length}, ${name}`}
          onClick={() => setAll(true)}
          className={`mt-2.5 text-[13px] max-md:py-1.5 ${TEXT_LINK}`}
        >
          Show all {rows.length}
        </button>
      ) : null}
    </>
  );
}
