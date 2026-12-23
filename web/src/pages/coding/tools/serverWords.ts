/** Who added a server, and what the person can do about it, in plain words. */

import type {
  CodingAgentId,
  CodingClaim,
  CodingExtension,
  CodingSetupItem,
} from '../../../api/coding';
import { fullName } from '../projectLook';
import type { Mark } from '../simple';
import { AGENT_NAMES, plainSentence, plural, serverName } from '../words';

/** One server with what decides where it stands on the page. */
export interface Server {
  row: CodingExtension;
  /** What the sessions show about its failures, for each project and agent. */
  claims: readonly CodingClaim[];
  /** The agents that load it and never used it. The person can switch it off for them. */
  idleFor: readonly CodingAgentId[];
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
    title: 'From another app',
    note: 'An app that starts your agents gives them these, such as T3 Code.',
    has: (origin) => origin === 'other_app',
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
  other_app: 'Another app gives it to your agent.',
};

const RECENT_MS = 30 * 24 * 3_600_000;

/** What failed long ago, or in a test folder that nobody chose, is nothing to repair now. */
export const failsNow = (
  { last_seen_at, repository, still_true }: CodingClaim,
  projects: readonly string[] = []
) =>
  still_true !== 'no' &&
  (!repository?.temporary || projects.includes(repository.id)) &&
  Date.parse(last_seen_at) > Date.now() - RECENT_MS;

/** An unused plugin is one thing to switch off, with all its servers. */
const isAbout = ({ kind, name }: CodingSetupItem, server: string) =>
  kind === 'plugin'
    ? server.startsWith(`plugin_${name.split('@')[0].replace(/[^a-zA-Z0-9_-]/g, '_')}_`)
    : kind === 'mcp_server' && name === server;

/** `unused` is what the person can switch off, so this page and Suggestions name the same servers. */
export function serversOf(
  extensions: readonly CodingExtension[],
  claims: readonly CodingClaim[],
  unused: readonly CodingSetupItem[],
  /** Those that the person chose. */
  projects?: readonly string[]
): Server[] {
  return extensions
    .filter(({ kind }) => kind === 'mcp_server')
    .map((row) => {
      const idleFor = unused
        .filter((item) => item.reason === 'unused' && isAbout(item, row.name))
        .map(({ agent }) => agent);
      return {
        row,
        claims: claims.filter(
          (claim) =>
            claim.kind === 'failing_extension' &&
            failsNow(claim, projects) &&
            claim.extension?.kind === 'mcp_server' &&
            claim.extension.name === row.name
        ),
        idleFor: [...new Set(idleFor)].sort(),
      };
    })
    .sort((a, b) => b.row.uses - a.row.uses || a.row.name.localeCompare(b.row.name));
}

export const markOf = ({ claims, idleFor }: Server): Mark =>
  claims.length > 0 ? 'repair' : idleFor.length > 0 ? 'decide' : 'plain';

/** "No Codex session used it". Another agent can use it, also when the filter leaves that one out. */
export const idleText = ({ idleFor }: Server, it = 'it') =>
  `No ${idleFor.map((agent) => AGENT_NAMES[agent]).join(' or ')} session used ${it}`;

/** "Fails in harbor-api", because in the other projects it can work. */
export function failsText({ claims }: Server): string {
  const projects = new Set(
    claims.map(({ repository }) => (repository ? fullName(repository) : undefined))
  );
  const [only] = projects;
  if (projects.size > 1) return `Fails in ${projects.size} projects`;
  return only ? `Fails in ${only}` : 'Fails often';
}

/** What the sessions of one agent in one project show about its failures. */
export const failureText = ({ agent, repository, says }: CodingClaim) =>
  `${repository ? `In ${fullName(repository)}, with` : 'With'} ${AGENT_NAMES[agent]}: ${says}`;

export function usedText(server: Server): string {
  const { claims, row } = server;
  const all = Math.max(row.listed_sessions, row.used_sessions);
  const used =
    row.used_sessions === 0
      ? `Not used in ${plural(all, 'session')}`
      : `Used in ${row.used_sessions} of ${plural(all, 'session')}`;
  return `${claims.length > 0 ? `${failsText(server)}. ` : ''}${used}`;
}

/** "1 server fails often, and you could switch off 3", or nothing when none of this is so. */
export function faultsIn(failing: number, idle: number): string | undefined {
  if (failing === 0) return idle > 0 ? `You could switch off ${plural(idle, 'server')}` : undefined;
  const fails = `${plural(failing, 'server')} ${failing === 1 ? 'fails' : 'fail'} often`;
  return idle > 0 ? `${fails}, and you could switch off ${idle}` : fails;
}

/** A connector is not in the setup, and an app can write its server there again. */
export const isOwn = ({ row: { origin } }: Server) =>
  origin !== 'provider' && origin !== 'other_app';

export function repairPrompt(server: Server): string {
  const { claims, row } = server;
  const says = claims.map(({ agent, repository, says }) => {
    const path = repository?.path ? ` (${repository.path})` : '';
    const where = repository ? `In my project ${fullName(repository)}${path}, with` : 'With';
    return `${where} ${AGENT_NAMES[agent]}: ${plainSentence(says)}`;
  });
  const ask = isOwn(server)
    ? 'Find out why its calls fail and correct what is wrong in the setup. If the fault is in the server itself, tell me what I can do. Then call it one time to check it.'
    : 'My account or an app manages it, so change no setup file. Read the errors of its last calls, call it one time, and tell me why it fails and what I can do, such as to sign in again.';
  return [`This is about my MCP server ${row.name}.`, ...says, ask].join(' ');
}

/** "calendar, mail and 2 more" */
export function namesOf(servers: readonly Server[]): string {
  const names = servers.map(({ row }) => serverName(row.name));
  if (names.length === 1) return names[0];
  const shown = names.length > 4 ? names.slice(0, 3) : names.slice(0, -1);
  const last = names.length > 4 ? `${names.length - 3} more` : names.at(-1);
  return `${shown.join(', ')} and ${last}`;
}
