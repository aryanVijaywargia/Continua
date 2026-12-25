import type {
  CodingCleanUp,
  CodingSetupItem,
  CodingSetupRequest,
  CodingSetupResults,
} from '../../../api/coding';
import { CLAIM_PREFIX } from './overview';
import { REPOSITORIES } from './plans';

/** One thing of the made-up setup, with the claim that it answers. */
type Planned = Omit<CodingSetupItem, 'id'> & { id: string; claim?: string };

const inUserSettings =
  'Continua switches it off in `~/.claude/settings.json`. The files of the skill stay, and new sessions start without it.';
const unusedSays = (what: string, sessions: number) =>
  `The ${what} was there in ${sessions} sessions in all your projects over 27 days, and no Claude Code session used it.`;
const { quill, tidepool } = REPOSITORIES;

const ruleOut = (path: string) =>
  `Continua takes the rule out of \`${path}/CLAUDE.md\` and keeps it to bring it back. The file belongs to the repository, so Git shows the change.`;

const skill = (name: string, more: Partial<Planned> = {}): Planned => ({
  id: `setup-${name}`,
  claim: `unused-claude_code-skill-${name}`,
  kind: 'skill',
  reason: 'unused',
  agent: 'claude_code',
  name,
  says: unusedSays(`skill \`${name}\``, 31),
  change: inUserSettings,
  ...more,
});

/** The file that a change is about, from its text. */
const fileOf = (text = '') => text.match(/(?:in|out of) `([^`]+)`/)?.[1];
const USER_SETTINGS = '~/.claude/settings.json';

const PLANNED: readonly Planned[] = [
  {
    id: 'setup-whiteboard',
    kind: 'mcp_server',
    reason: 'missing',
    agent: 'claude_code',
    name: 'whiteboard',
    says: 'The MCP server `whiteboard` cannot start: its program `~/tools/whiteboard/server` is not there any more.',
    change:
      'Continua switches it off in `~/.claude/settings.json`. The server stays set up, and new sessions in all your projects start without it. A server with the same name in any other project is off then too.',
  },
  {
    id: 'setup-rule-tabs',
    kind: 'rule',
    reason: 'double',
    agent: 'claude_code',
    name: 'Run the linter before each commit and fix what it finds.',
    repository: { id: quill.id, name: quill.name, path: quill.path },
    says: 'The rule “Run the linter before each commit and fix what it finds.” is in line 41 of CLAUDE.md and also in line 7 of CLAUDE.md, so the agent reads it two times.',
    change: ruleOut(quill.path),
  },
  {
    ...skill('calendar'),
    claim: 'unused-claude_code-mcp_server-calendar',
    kind: 'mcp_server',
    says: unusedSays('MCP server `calendar`', 31),
    change:
      'Continua switches it off in `~/.claude/settings.json`. The server stays set up, and new sessions in all your projects start without it. A server with the same name in any other project is off then too.',
  },
  skill('pdf-forms'),
  skill('brand-colors'),
  {
    id: 'setup-design-kit',
    kind: 'plugin',
    reason: 'unused',
    agent: 'claude_code',
    name: 'design-kit',
    says: 'The plugin `design-kit` was there in 31 sessions over 27 days with 3 skills, and no session used anything of it.',
    change:
      'Continua switches it off in `~/.claude/settings.json`. The plugin stays installed, and new sessions start without it.',
  },
  {
    id: 'setup-claude_ai_Whiteboard',
    claim: 'unused-claude_code-mcp_server-claude_ai_Whiteboard',
    kind: 'mcp_server',
    reason: 'unused',
    agent: 'claude_code',
    name: 'claude_ai_Whiteboard',
    says: unusedSays('MCP server `claude_ai_Whiteboard`', 31),
    by_hand: 'It comes from claude.ai. Type /mcp in Claude Code to switch it off.',
  },
  {
    id: 'setup-rule-seed',
    kind: 'rule',
    reason: 'old_rule',
    agent: 'claude_code',
    name: 'Fill the database with `npm run db:seed` before the tests.',
    repository: { id: tidepool.id, name: tidepool.name, path: tidepool.path },
    says: 'The rule “Fill the database with `npm run db:seed` before the tests.” in line 18 of CLAUDE.md names `npm run db:seed`, which this project does not have any more.',
    change: `${ruleOut(tidepool.path)} If the rule still matters, ask your agent to correct it instead.`,
  },
];

/** Starts the id of a change, which is another one than that of the item. */
const BACK = 'change-';
/** Starts the id of the claim about a server that fails. */
export const FAILING_SERVER = `${CLAIM_PREFIX}failing_extension-`;
/** Starts the id of the change of what went by its name. */
const BY_NAME = 'skill-';

/** The made-up setup, with what the person switched off or keeps. */
export class SampleSetup {
  private readonly states = new Map<string, { state: 'off' | 'kept'; at: string }>();

  list(sees: (item: CodingSetupItem) => boolean): CodingCleanUp {
    const items: CodingSetupItem[] = [];
    const done: CodingSetupItem[] = [];
    for (const planned of PLANNED) {
      const file = fileOf(planned.change);
      const item: CodingSetupItem = { ...planned, ...(file ? { file } : {}) };
      delete (item as Planned).claim;
      if (!sees(item)) continue;
      const state = this.states.get(item.id);
      if (!state) items.push(item);
      else {
        const { agent, kind, name, repository, says } = item;
        done.push({
          id: BACK + item.id,
          kind,
          agent,
          name,
          ...(repository ? { repository } : {}),
          says:
            state.state === 'kept'
              ? says
              : kind === 'rule'
                ? `Continua took it out of \`${file}\`.`
                : `Continua switched it off in \`${file}\`.`,
          ...state,
        });
      }
    }
    for (const [name, { at, claim }] of this.named) {
      const item: CodingSetupItem = {
        id: BY_NAME + name,
        kind: claim ? 'mcp_server' : 'skill',
        agent: 'claude_code',
        name,
        says: 'Continua switched it off in `~/.claude/settings.json`.',
        state: 'off',
        at,
      };
      if (sees(item)) done.push(item);
    }
    return { reading: false, items, done: done.reverse() };
  }

  /** What the person switched off by its name, such as a skill after a test, and when. */
  private readonly named = new Map<string, { at: string; claim?: string }>();

  skillsOff(): ReadonlySet<string> {
    return new Set([...this.named].flatMap(([name, { claim }]) => (claim ? [] : [name])));
  }

  /** Returns what became of each, and the claims that the change answers or not any more. */
  change({ action, ids }: CodingSetupRequest): CodingSetupResults & { claims: string[] } {
    const claims: string[] = [];
    const results = ids.map((id) => {
      const name = id.startsWith(BY_NAME) ? id.slice(BY_NAME.length) : id;
      if (action === 'switch_off_skills') {
        this.named.set(id, { at: new Date().toISOString() });
        return { id, name, done: true, change: BY_NAME + id, file: USER_SETTINGS };
      }
      if (action === 'switch_off_servers') {
        const server = id.slice(FAILING_SERVER.length);
        this.named.set(server, { at: new Date().toISOString(), claim: id });
        claims.push(id);
        return { id, name: server, done: true, change: BY_NAME + server, file: USER_SETTINGS };
      }
      if (id.startsWith(BY_NAME)) {
        const claim = this.named.get(name)?.claim;
        if (claim) claims.push(claim);
        this.named.delete(name);
        return { id, name, done: true };
      }
      const item = PLANNED.find(
        (planned) => (action === 'bring_back' ? BACK : '') + planned.id === id
      );
      if (!item)
        return {
          id,
          done: false,
          problem: 'It is not there any more. Look again.',
        };
      if (item.claim && action !== 'keep') claims.push(CLAIM_PREFIX + item.claim);
      if (action === 'bring_back') {
        this.states.delete(item.id);
        return { id, name: item.name, done: true };
      }
      this.states.set(id, {
        state: action === 'keep' ? 'kept' : 'off',
        at: new Date().toISOString(),
      });
      return {
        id,
        name: item.name,
        done: true,
        change: BACK + id,
        ...(action === 'switch_off' ? { file: fileOf(item.change) } : {}),
      };
    });
    return { results, claims };
  }
}
