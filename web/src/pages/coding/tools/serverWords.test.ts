import { describe, expect, it } from 'vitest';
import type { CodingClaim, CodingExtension, CodingSetupItem } from '../../../api/coding';
import { faultsIn, failureText, idleText, repairPrompt, serversOf, usedText } from './serverWords';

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
  can_add: false,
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

describe('the switch of a server that no session used', () => {
  it('names the project, or says that it is for all', () => {
    const change = 'Continua switches it off in .claude/settings.local.json.';
    const item = { ...unused('claude_code'), change };
    const repository = { id: 'shop', name: 'shop' };
    expect(serverOf([], [{ ...item, repository }]).off).toMatchObject({
      change: `In shop: ${change}`,
      where: 'shop',
    });
    expect(serverOf([], [item]).off).toMatchObject({
      change,
      where: 'all projects of Claude Code',
    });
  });
});

describe('a server that fails', () => {
  it('names the project, because it can work in the others', () => {
    const server = serverOf([claim('shop')]);
    expect(usedText(server)).toBe('Fails in shop. Used in 12 of 40 sessions');
    expect(failureText(server.claims[0])).toMatch(/^In shop, with Claude Code: The MCP server/);
    expect(repairPrompt(server)).toContain(
      'In my project shop (~/code/shop), with Claude Code: The MCP server'
    );
    expect(usedText(serverOf([claim('shop'), claim('blog')]))).toMatch(/^Fails in 2 projects\. /);
  });

  it('is nothing to repair when that is over, long ago, or only in a test folder', () => {
    const old = new Date(Date.now() - 45 * DAY).toISOString();
    const repository = { id: 'try', name: 'try', temporary: true };
    for (const more of [{ still_true: 'no' as const }, { last_seen_at: old }, { repository }]) {
      expect(serverOf([claim('shop', more)]).claims).toHaveLength(0);
    }
  });

  it('names each agent when two fail in one project', () => {
    const both = serverOf([claim('shop'), claim('shop', { agent: 'codex' })]);
    expect(usedText(both)).toMatch(/^Fails in shop\. /);
    expect(repairPrompt(both)).toMatch(/with Claude Code: .+ with Codex: /);
  });

  it('is there in a test folder that the person chose', () => {
    const inTry = claim('try', { repository: { id: 'try', name: 'try', temporary: true } });
    expect(serversOf([row()], [inTry], [], ['try'])[0].claims).toHaveLength(1);
  });

  it('asks for no repair of the setup when it is a connector', () => {
    expect(repairPrompt(serverOf([claim('shop')]))).toContain('correct what is wrong in the setup');
    const connector = repairPrompt(serverOf([claim('shop')], [], { origin: 'provider' }));
    expect(connector).not.toContain('correct what is wrong');
    expect(connector).toContain('sign in again');
  });
});

describe('a server that is not used', () => {
  it('says which agent never used it, because another one can use it', () => {
    const server = serverOf([], [unused('codex')]);
    expect(idleText(server)).toBe('No Codex session used it');
    expect(usedText(server)).toBe('Used in 12 of 40 sessions');
    expect(idleText(serverOf([], [unused('codex'), unused('claude_code')]), 'them')).toBe(
      'No Claude Code or Codex session used them'
    );
  });

  it('is counted beside those that fail', () => {
    expect(faultsIn(0, 0)).toBeUndefined();
    expect(faultsIn(0, 1)).toBe('You could switch off 1 server');
    expect(faultsIn(2, 3)).toBe('2 servers fail often, and you could switch off 3');
  });
});

describe('what switches a server off', () => {
  const off = { change: 'It changes a file.', all_projects: false };

  it('is there for the places where Continua can do it', () => {
    const server = serverOf([claim('one', { switch_off: off }), claim('two')]);
    expect(server.off).toEqual({
      change: 'In one: It changes a file.',
      where: 'one',
      request: { action: 'switch_off_servers', ids: ['claim_one'] },
    });
    expect(serverOf([claim('two')]).off).toBeUndefined();
  });

  it('is there for one unused entry that Continua can change', () => {
    const item = { ...unused('codex'), change: 'It changes a file.' };
    expect(serverOf([], [item]).off).toMatchObject({ where: 'all projects of Codex' });
    expect(serverOf([], [unused('codex')]).off).toBeUndefined();
    expect(serverOf([], [item, { ...item, id: 'other' }]).off).toBeUndefined();
  });

  it('is not there for what an app or an account manages', () => {
    const claims = [claim('one', { switch_off: off })];
    const [server] = serversOf([row({ origin: 'provider' })], claims, []);
    expect(server.off).toBeUndefined();
  });
});
