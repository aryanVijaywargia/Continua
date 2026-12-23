/** Who added a server, and what the person can do about it, in plain words. */

import type { CodingClaim, CodingExtension, CodingSetupItem } from '../../../api/coding';
import type { Mark } from '../simple';
import { plainSentence, plural, serverName } from '../words';

/** One server with what decides where it stands on the page. */
export interface Server {
  row: CodingExtension;
  /** What the sessions show about its failures. */
  claim?: CodingClaim;
  /** No session used it, and the person can switch it off. */
  isIdle: boolean;
}

export const ORIGINS: ReadonlyArray<{
  title: string;
  note: string;
  has: (origin: CodingExtension['origin']) => boolean;
}> = [
  {
    title: 'Added by you',
    note: 'They are in your setup, in a project, or came with a plugin that you installed.',
    has: (origin) => origin === 'user' || origin === 'project' || origin === 'plugin',
  },
  {
    title: 'From your provider',
    note: 'Connectors of your Claude or ChatGPT account, and servers that the app brings itself.',
    has: (origin) => origin === 'provider',
  },
  {
    title: 'Not known',
    note: 'Continua did not find who added these.',
    has: (origin) => origin === undefined,
  },
];

/** The sentence below the name of one server. */
export const ORIGIN_TEXT: Record<NonNullable<CodingExtension['origin']>, string> = {
  user: 'You added it, for all projects.',
  project: 'It is in the setup of a project.',
  plugin: 'It came with a plugin.',
  provider: 'It comes from your provider: a connector of your account, or a part of the app.',
};

/** An unused plugin is one thing to switch off, with all its servers. */
const isAbout = ({ kind, name }: CodingSetupItem, server: string) =>
  kind === 'plugin'
    ? server.startsWith(`plugin_${name.split('@')[0].replace(/[^a-zA-Z0-9_-]/g, '_')}_`)
    : kind === 'mcp_server' && name === server;

/** `unused` is what the person can switch off, so this page and Suggestions name the same servers. */
export function serversOf(
  extensions: readonly CodingExtension[],
  claims: readonly CodingClaim[],
  unused: readonly CodingSetupItem[]
): Server[] {
  return extensions
    .filter(({ kind }) => kind === 'mcp_server')
    .map((row) => ({
      row,
      claim: claims.find(
        ({ extension, kind, still_true }) =>
          kind === 'failing_extension' &&
          still_true !== 'no' &&
          extension?.kind === 'mcp_server' &&
          extension.name === row.name
      ),
      isIdle:
        row.uses === 0 &&
        unused.some((item) => item.reason === 'unused' && isAbout(item, row.name)),
    }))
    .sort((a, b) => b.row.uses - a.row.uses || a.row.name.localeCompare(b.row.name));
}

export const markOf = ({ claim, isIdle }: Server): Mark =>
  claim ? 'repair' : isIdle ? 'decide' : 'plain';

export function usedText({ claim, isIdle, row }: Server): string {
  const all = Math.max(row.listed_sessions, row.used_sessions);
  const used = isIdle
    ? `Never used in ${plural(all, 'session')}`
    : row.used_sessions === 0
      ? `Not used in ${plural(all, 'session')}`
      : `Used in ${row.used_sessions} of ${plural(all, 'session')}`;
  return `${claim ? 'Fails often. ' : ''}${used}`;
}

/** "1 server fails often, and 3 were never used", or nothing when none of this is so. */
export function faultsIn(failing: number, idle: number): string | undefined {
  const unused = `${plural(idle, 'server')} ${idle === 1 ? 'was' : 'were'} never used`;
  if (failing === 0) return idle > 0 ? unused : undefined;
  const fails = `${plural(failing, 'server')} ${failing === 1 ? 'fails' : 'fail'} often`;
  return idle > 0 ? `${fails}, and ${idle} ${idle === 1 ? 'was' : 'were'} never used` : fails;
}

export const repairPrompt = ({ claim, row }: Server) =>
  `This is about my MCP server ${row.name}. ${plainSentence(claim?.says ?? '')} Find out why its calls fail and correct what is wrong in the setup. If the fault is in the server itself, tell me what I can do. Then call it one time to check it.`;

/** "calendar, mail and 2 more" */
export function namesOf(servers: readonly Server[]): string {
  const names = servers.map(({ row }) => serverName(row.name));
  if (names.length === 1) return names[0];
  const shown = names.length > 4 ? names.slice(0, 3) : names.slice(0, -1);
  const last = names.length > 4 ? `${names.length - 3} more` : names.at(-1);
  return `${shown.join(', ')} and ${last}`;
}
