import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingClaim } from '../../../api/coding';
import { Code, Sentence, TEXT_LINK } from '../kit';
import {
  AGENT_NAMES,
  findingPath,
  findingTitle,
  plural,
  proofPath,
  serverName,
  skillPath,
} from '../words';
import { Decide } from './Decide';
import { Change, Part, ToCleanUp } from './parts';
import type { Reason, Suggestion } from './useSuggestions';

/** So many are there at once. The others come with a click. */
const SHOWN = 6;

/** A suggestion that several things ask for: the change once, and below it all of them. */
export function GroupBody({ suggestion: { claim, reasons } }: { suggestion: Suggestion }) {
  if (claim.kind === 'unused_extension') {
    return <UnusedExtensions claim={claim} reasons={reasons} />;
  }
  return (
    <>
      <Part title="What Continua saw">
        {claim.kind === 'unmarked_failures'
          ? 'The output of these checks shows a failure, but the agent got no error with it, so it can miss it and go on. '
          : ''}
        Open one to see its proof, or to make a skill or an eval from it.
      </Part>
      <Rows
        name="the ones of this change"
        rows={reasons.map(({ about, finding, id }) => (
          <li key={id} className="border-b border-line leading-[1.45] last:border-b-0">
            {finding ? (
              <Link
                to={findingPath(finding.id)}
                className="block py-2 underline-offset-[3px] [overflow-wrap:anywhere] hover:underline max-md:py-2.5"
              >
                {findingTitle(finding)}
              </Link>
            ) : (
              <span className="block py-2">
                {id === claim.id ? <Sentence>{about}</Sentence> : <Code>{about}</Code>}
              </span>
            )}
          </li>
        ))}
      />
      <Part title="What would help">
        One change is good for all {reasons.length}.
        {claim.where || !claim.change ? null : (
          <>
            {' '}
            <Sentence>{claim.change}</Sentence>
          </>
        )}
      </Part>
      {claim.where && claim.change ? <Change file={claim.where} text={claim.change} /> : null}
      <Decide reasons={reasons} change={claim.where ? claim.change : undefined} />
    </>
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
      <Part title="What Continua saw">
        {AGENT_NAMES[agent]} had each of these in many sessions, and no session used it.{' '}
        {proof[0] ? (
          <Link to={proofPath(proof[0])} className={TEXT_LINK}>
            Show the newest one
          </Link>
        ) : null}
      </Part>
      <Rows
        name="the places they come from"
        rows={rows.map(([source, names]) => (
          <li
            key={source}
            className="flex flex-wrap gap-x-6 gap-y-0.5 border-b border-line py-2 leading-[1.5] last:border-b-0"
          >
            <span className="w-[220px] min-w-0">
              <span className="block break-words font-medium">{source}</span>
              <span className="block text-xs text-fg-3">
                {plural(names.length, source === SERVERS ? 'server' : 'skill')}
              </span>
            </span>
            <span className="min-w-0 flex-[1_1_260px] font-mono text-xs leading-[1.65] [overflow-wrap:anywhere]">
              {[...names].sort().map((name, index) => (
                <span key={name}>
                  {index > 0 ? ', ' : ''}
                  {source === SERVERS ? (
                    serverName(name)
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
      <Part title="What would help">
        Switch off what you no longer need.
        {hasPlugins
          ? ' A plugin goes off as a whole, so look first if you use another part of it.'
          : ''}
      </Part>
      <Decide reasons={reasons}>
        <ToCleanUp />
      </Decide>
    </>
  );
}

function Rows({ name, rows }: { name: string; rows: readonly ReactNode[] }) {
  const [all, setAll] = useState(false);
  // One more row takes no more room than the button.
  const shown = all || rows.length <= SHOWN + 1 ? rows : rows.slice(0, SHOWN);
  return (
    <>
      <ul className="m-0 mt-2.5 list-none border-t border-line p-0">{shown}</ul>
      {shown.length < rows.length ? (
        <button
          type="button"
          aria-label={`Show all ${rows.length}, ${name}`}
          onClick={() => setAll(true)}
          className={`mt-1 max-md:min-h-[40px] ${TEXT_LINK}`}
        >
          Show all {rows.length}
        </button>
      ) : null}
    </>
  );
}
