import { describe, expect, it } from 'vitest';
import type { CodingClaim, CodingExtension, CodingSetupItem } from '../../../api/coding';
import { faultsIn, failureText, repairPrompt, serversOf, usedText } from './serverWords';

const DAY = 24 * 3_600_000;
const row = (more: Partial<CodingExtension> = {}): CodingExtension => ({
  kind: 'mcp_server',
  name: 'boards',
  listed_sessions: 40,
  used_sessions: 12,
  uses: 30,
  failed: 0,
  uses_over_time: [],
  used_by: [],
  ...more,
});
const claim = (project: string, more: Partial<CodingClaim> = {}): CodingClaim => ({
  id: `claim_${project}`,
  kind: 'failing_extension',
  says: 'The MCP server `boards` failed 4 of 4 times.',
  agent: 'claude_code',
  scope: 'project',
  repository: { id: project, name: project, path: `~/code/${project}` },
  times: 4,
  sessions: 2,
  of_sessions: 2,
  first_seen_at: new Date(Date.now() - 9 * DAY).toISOString(),
  last_seen_at: new Date(Date.now() - DAY).toISOString(),
  still_true: 'yes',
  proof: [],
  next: '',
  extension: { kind: 'mcp_server', name: 'boards' },
  ...more,
});
const unused = (agent: CodingSetupItem['agent']): CodingSetupItem => ({
  id: agent,
  kind: 'mcp_server',
  reason: 'unused',
  agent,
  name: 'boards',
  says: '',
});
const serverOf = (
  claims: CodingClaim[],
  items: CodingSetupItem[] = [],
  more?: Partial<CodingExtension>
) => serversOf([row(more)], claims, items)[0];

describe('a server that fails', () => {
  it('names the project, because it can work in the others', () => {
    const server = serverOf([claim('shop')]);
    expect(usedText(server)).toBe('Fails in shop. Used in 12 of 40 sessions');
    expect(failureText(server.claims[0])).toMatch(/^In shop: The MCP server/);
    expect(repairPrompt(server)).toContain('In my project shop (~/code/shop): The MCP server');
    expect(usedText(serverOf([claim('shop'), claim('blog')]))).toMatch(/^Fails in 2 projects\. /);
  });

  it('is nothing to repair when that is over, long ago, or only in a test folder', () => {
    const old = new Date(Date.now() - 45 * DAY).toISOString();
    const repository = { id: 'try', name: 'try', temporary: true };
    for (const more of [{ still_true: 'no' as const }, { last_seen_at: old }, { repository }]) {
      expect(serverOf([claim('shop', more)]).claims).toHaveLength(0);
    }
  });

  it('asks for no repair of the setup when it is a connector', () => {
    expect(repairPrompt(serverOf([claim('shop')]))).toContain('correct what is wrong in the setup');
    const connector = repairPrompt(serverOf([claim('shop')], [], { origin: 'provider' }));
    expect(connector).not.toContain('correct what is wrong');
    expect(connector).toContain('sign in again');
  });
});

describe('a server that is not used', () => {
  it('says which agent never used it when another one did', () => {
    const server = serverOf([], [unused('codex')]);
    expect(server.isIdle).toBe(false);
    expect(usedText(server)).toBe('Used in 12 of 40 sessions, none of Codex');
  });

  it('was never used when no agent did', () => {
    const none = { uses: 0, used_sessions: 0 };
    const server = serverOf([], [unused('codex'), unused('claude_code')], none);
    expect(server.isIdle).toBe(true);
    expect(usedText(server)).toBe('Never used in 40 sessions');
  });

  it('is counted beside those that fail', () => {
    expect(faultsIn(0, 0)).toBeUndefined();
    expect(faultsIn(0, 1)).toBe('You could switch off 1 server');
    expect(faultsIn(2, 3)).toBe('2 servers fail often, and you could switch off 3');
  });
});
