/** What Continua does not copy: it says what is different, and what a safe way is. */

import { Check, Minus } from 'lucide-react';
import { TD, TEXT_LINK, TH } from '../kit';
import { Block, CopyForAgent, Item } from '../simple';
import { AGENT_NAMES } from '../words';
import { Nothing } from './parts';
import { AGENTS, type SetupProject } from './sample';

export function Hooks({ project: { hooks } }: { project: SetupProject }) {
  if (hooks.length === 0) {
    return (
      <Nothing title="No hooks here">
        No agent has a hook in this project. A hook is a script that runs at a certain moment, such
        as before each command.
      </Nothing>
    );
  }
  return (
    <Block
      title="Hooks that only Claude Code has"
      note="Continua does not copy a hook, because in another agent it may not stop anything, and nobody would notice. Let your agent set it up and test it."
    >
      {hooks.map(({ file, prompt, says, title }) => (
        <Item
          key={file}
          mark={prompt ? 'decide' : 'plain'}
          title={title}
          why={
            <>
              {says}
              <span className="block font-mono text-xs text-fg-3">{file}</span>
            </>
          }
          action={prompt ? <CopyForAgent text={prompt} what={title} /> : null}
        />
      ))}
      <li className="py-3 text-xs leading-[1.5] text-fg-3">
        A new hook in Codex does nothing until you trust it there with /hooks.
      </li>
    </Block>
  );
}

const AGENTSYNC = 'https://docs.rs/crate/agentsync/1.39.0';

export function Servers({ project: { servers } }: { project: SetupProject }) {
  if (servers.length === 0) {
    return (
      <Nothing title="No MCP servers here">No agent has an MCP server in this project.</Nothing>
    );
  }
  return (
    <Block
      title="MCP servers of each agent"
      note="Continua does not write these settings. Each agent has its own format, and there can be keys in them."
    >
      <li className="overflow-x-auto pb-2">
        <table className="w-full border-collapse">
          <thead>
            <tr>
              <th className={TH}>Server</th>
              {AGENTS.map((agent) => (
                <th key={agent} className={TH}>
                  {AGENT_NAMES[agent]}
                </th>
              ))}
              <th className={`${TH} max-md:hidden`}>What Continua sees</th>
            </tr>
          </thead>
          <tbody>
            {servers.map(({ gets, name, says }) => (
              <tr key={name}>
                <td className={`${TD} font-medium`}>{name}</td>
                {AGENTS.map((agent) => (
                  <td key={agent} className={TD}>
                    {gets.includes(agent) ? (
                      <Check aria-label="Yes" className="h-4 w-4 text-ok" />
                    ) : (
                      <Minus aria-label="No" className="h-4 w-4 text-fg-3" />
                    )}
                  </td>
                ))}
                <td className={`${TD} text-fg-2 max-md:hidden`}>{says}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </li>
      <li className="py-3 leading-[1.5] text-fg-2">
        Do you want the same servers in many agents, or for a whole team? A tool such as{' '}
        <a className={TEXT_LINK} href={AGENTSYNC} target="_blank" rel="noreferrer">
          agentsync
        </a>{' '}
        writes these settings from one file. It is free. Continua sees when a project uses it, and
        then leaves its files alone.
      </li>
    </Block>
  );
}
