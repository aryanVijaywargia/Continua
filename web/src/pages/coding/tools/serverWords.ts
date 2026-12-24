/** Who added a server, and what the person can do about it, in plain words. */

import type {
  CodingAgentId,
  CodingClaim,
  CodingExtension,
  CodingSetupItem,
  CodingSetupRequest,
} from '../../../api/coding';
import { fullName } from '../projectLook';
import type { Mark } from '../simple';
import { AGENT_NAMES, hasNoName, plainSentence, plural } from '../words';

/** One server with what decides where it stands on the page. */
export interface Server {
  row: CodingExtension;
  /** What the sessions show about its failures, for each project and agent. */
  claims: readonly CodingClaim[];
  /** The agents that load it and never used it. The person can switch it off for them. */
  idleFor: readonly CodingAgentId[];
  /** What switches it off, when Continua can do that: the request, what it changes, and for which projects. */
  off?: { change: string; request: CodingSetupRequest; where: string };
}

/** The id of its link in the table. */
export const idOf = (name: string) => `server-${name}`;

/** Where a server comes from, in the table and above it. */
export const ORIGIN_NAMES: Record<NonNullable<CodingExtension['origin']>, string> = {
  user: 'Yours',
  project: 'Project',
  plugin: 'Plugin',
  provider: 'Your provider',
  other_app: 'Another app',
};

/** The sentence below the name of one server. */
export const ORIGIN_TEXT: Record<NonNullable<CodingExtension['origin']>, string> = {
  user: 'You added it, for all projects.',
  project: 'It is in the setup of a project.',
  plugin: 'It came with a plugin.',
  provider: 'It comes from your provider: a connector of your account, or a part of the app.',
  other_app: 'Another app gives it to your agent.',
};

/** The same in a word or two, after a name. */
export const ORIGIN_WORDS: Record<NonNullable<CodingExtension['origin']>, string> = {
  user: 'yours',
  project: 'project',
  plugin: 'plugin',
  provider: 'provider',
  other_app: 'other app',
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

/** What the sessions of each project and agent show about one server is a claim of its own. */
function offOf(claims: readonly CodingClaim[], idle: readonly CodingSetupItem[]): Server['off'] {
  if (claims.length > 0) {
    const known = claims.flatMap(({ agent, id, repository, switch_off }) => {
      if (!switch_off) return [];
      const { all_projects, change } = switch_off;
      const project = repository ? fullName(repository) : 'its project';
      return all_projects
        ? { id, change, where: `all projects of ${AGENT_NAMES[agent]}` }
        : { id, change: `In ${project}: ${change}`, where: project };
    });
    if (known.length === 0) return undefined;
    return {
      change: [...new Set(known.map(({ change }) => change))].join(' '),
      where: [...new Set(known.map(({ where }) => where))].join(' and '),
      request: { action: 'switch_off_servers', ids: known.map(({ id }) => id) },
    };
  }
  // Several places, or a whole plugin, are a choice that Suggestions shows.
  const [item] = idle;
  if (idle.length !== 1 || item.kind !== 'mcp_server' || !item.change) return undefined;
  const project = item.repository && fullName(item.repository);
  return {
    change: project ? `In ${project}: ${item.change}` : item.change,
    where: project ?? `all projects of ${AGENT_NAMES[item.agent]}`,
    request: { action: 'switch_off', ids: [item.id] },
  };
}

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
      const idle = unused.filter((item) => item.reason === 'unused' && isAbout(item, row.name));
      const failing = claims.filter(
        (claim) =>
          claim.kind === 'failing_extension' &&
          failsNow(claim, projects) &&
          claim.extension?.kind === 'mcp_server' &&
          claim.extension.name === row.name
      );
      const server: Server = {
        row,
        claims: failing,
        idleFor: [...new Set(idle.map(({ agent }) => agent))].sort(),
      };
      const off = isOwn(server) ? offOf(failing, idle) : undefined;
      return off ? { ...server, off } : server;
    })
    .sort((a, b) => b.row.uses - a.row.uses || a.row.name.localeCompare(b.row.name));
}

/** How the chosen time used each server. What asks for something comes first, then the most used one. */
export function serverRows(servers: readonly Server[], inPeriod: readonly CodingExtension[]) {
  const byName = new Map(
    inPeriod.filter(({ kind }) => kind === 'mcp_server').map((row) => [row.name, row])
  );
  // Those without a name and those of temporary folders tell the least.
  const rank = ({ claims, idleFor, row }: Server) =>
    claims.length > 0
      ? 0
      : idleFor.length > 0
        ? 1
        : row.only_temporary || hasNoName(row.name)
          ? 3
          : 2;
  return servers
    .map((server) => {
      const row = byName.get(server.row.name);
      return {
        server,
        had: row ? Math.max(row.listed_sessions, row.used_sessions) : 0,
        used: row?.used_sessions ?? 0,
        calls: row?.uses ?? 0,
        failed: row?.failed ?? 0,
      };
    })
    .sort(
      (a, b) =>
        rank(a.server) - rank(b.server) ||
        b.used - a.used ||
        b.had - a.had ||
        a.server.row.name.localeCompare(b.server.row.name)
    );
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
