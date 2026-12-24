/** Made-up repairs: an agent that needs some seconds, and the changes that it would make. */

import type {
  CodingHelper,
  CodingRepair,
  CodingRepairChange,
  CodingRepairFile,
  CodingRepairFileList,
  CodingRepairRequest,
  CodingSkillAdvice,
} from '../../../api/coding';
import { ApiError } from '../../../api/client';

const words = (name: string) => name.replaceAll('-', ' ');
const titleOf = (name: string) => words(name).replace(/^./, (letter) => letter.toUpperCase());

/** The file of a made-up skill, before and after its repair. */
function changeOf({ facts, files: [path], name }: CodingSkillAdvice): CodingRepairFile {
  const file = (matter: string, step: string) =>
    `---\nname: ${name}\n${matter}---\n\n# ${titleOf(name)}\n\n1. Look at what changed since the last time.\n2. ${step}\n3. Say in one paragraph what you did.\n`;
  const [fact] = facts;
  const about = `description: Use this for the task “${words(name)}”, before you open a pull request.\n`;
  const own = {
    skill: name,
    path: path ?? `~/.claude/skills/${name}/SKILL.md`,
    saved: false,
    in_git: false,
  };
  if (fact.kind === 'no_description') {
    const step = 'Go through the list below and correct what is wrong.';
    return { ...own, before: file('', step), after: file(about, step) };
  }
  const [, gone = ''] = fact.says.match(/`([^`]+)`/) ?? [];
  const now =
    fact.kind === 'command_fails' ? 'npm run release:notes' : gone.replace(/^(\w+)\//, 'tools/$1/');
  return {
    ...own,
    before: file(about, `Run \`${gone}\` and read what it says.`),
    after: file(about, `Run \`${now}\` and read what it says.`),
  };
}

const RIGHT_COMMAND = 'Use `npm run lint` to check the code. There is no script `npm run check`.';
const LINE =
  'Before `git push`, open a pull request for the branch, and never push with force. If a push with force seems needed, ask the user first.';

const NEW_SKILL: CodingRepairFile = {
  skill: 'start-local-setup',
  path: '~/code/harbor-api/.agents/skills/start-local-setup/SKILL.md',
  saved: false,
  after: `---
name: start-local-setup
description: Starts the services of this project and brings the database up to date. Use it at the start of a task that runs the app or its tests.
---

# Start the local setup

1. Run \`docker compose --file deploy/compose.dev.yml up --detach --wait\`. It starts all three services.
2. Run \`uv sync\`.
3. Run \`uv run alembic upgrade head\`.
4. If a command fails, stop and say which one.

## Check the result

\`uv run alembic current\` shows the newest migration.
`,
};

const SAYS: Record<CodingRepairRequest['kind'], (count: number) => string> = {
  compare_rules: () => 'I found two pairs.',
  new_skill: () =>
    'The skill starts the services, installs the packages and brings the database up to date. I am not sure if each task needs all three services.',
  line: () =>
    'The hook wants a pull request in place of a push with force. I saw that in its script, .claude/hooks/guard.sh.',
  no_description: (count) =>
    count === 1
      ? 'I read the skill and wrote one sentence that says when to use it.'
      : `I read the ${count} skills and wrote one sentence for each that says when to use it.`,
  command_fails: () =>
    'package.json has no such script any more. The script “release:notes” does the same, so the skill names that one now. I did not run it.',
  gone: () => 'The file was moved to the folder tools, so the skill names its new place now.',
};

const SAYS_RIGHT =
  'package.json has no script “check”, but it has “lint”, which runs the same tools. Nobody has run it yet.';

export class SampleRepairs {
  private readonly repairs: CodingRepair[] = [];
  private helper?: CodingHelper;

  constructor(
    state: CodingHelper['state'] | undefined,
    private readonly takesMs: number
  ) {
    if (state) {
      this.helper = {
        agent: 'claude_code',
        state,
        ...(state === 'ready' ? { pays: 'plan', model: 'Sonnet' } : {}),
      };
    }
  }

  helpers() {
    return { helpers: this.helper ? [this.helper] : [] };
  }

  setKey(key: string) {
    this.helper = key
      ? {
          agent: 'claude_code',
          state: 'ready',
          pays: 'api_key',
          key_source: 'continua',
          key_last4: key.slice(-4),
          model: 'Sonnet',
          max_usd: 5,
        }
      : { agent: 'claude_code', state: 'signed_out' };
    return this.helpers();
  }

  files(skills: readonly CodingSkillAdvice[]): CodingRepairFileList {
    const places = skills.map(changeOf);
    return {
      files: places.map(({ path, skill }) => ({ skill, path, in_git: false })),
      linked: [],
    };
  }

  /** The skills whose faults are gone. */
  repaired(): Set<string> {
    return new Set(
      this.repairs.flatMap(({ files, state }) =>
        state === 'saved' ? files.filter(({ saved }) => saved).map(({ skill }) => skill) : []
      )
    );
  }

  /** Whether the agent compared the rules of a project. */
  hasCompared(project: string): boolean {
    return this.repairs.some((one) => one.project === project && one.state === 'ready');
  }

  /** The line that waits for the person, by the claim that asks for it. */
  lineFor(claim: string): string | undefined {
    const repair = this.repairs.find((one) => one.claim === claim);
    return repair?.state === 'ready' ? repair.line : undefined;
  }

  list(): CodingRepair[] {
    return this.repairs.map((repair) => ({ ...this.now(repair), files: [] }));
  }

  get(id: string): CodingRepair {
    const repair = this.repairs.find((one) => one.id === id);
    if (!repair) throw new ApiError(404, 'coding_not_found', 'There is no such repair.');
    return { ...this.now(repair) };
  }

  start(body: CodingRepairRequest, skills: readonly CodingSkillAdvice[]): CodingRepair {
    const repair: CodingRepair = {
      id: `repair-${this.repairs.length + 1}`,
      kind: body.kind,
      skills: body.skills ?? [],
      ...(body.claim ? { claim: body.claim } : {}),
      ...(body.project ? { project: body.project } : {}),
      agent: 'claude_code',
      state: 'working',
      started_at: new Date().toISOString(),
      files: body.kind === 'new_skill' ? [{ ...NEW_SKILL }] : skills.map(changeOf),
    };
    this.repairs.unshift(repair);
    return { ...repair, files: [] };
  }

  change(id: string, { action, skills }: CodingRepairChange): CodingRepair {
    this.get(id);
    const repair = this.repairs.find((one) => one.id === id)!;
    const states = {
      save: 'saved',
      discard: 'discarded',
      stop: 'stopped',
      undo: 'undone',
    } as const;
    repair.state = states[action];
    repair.decided_at = new Date().toISOString();
    repair.files = repair.files.map((file) => ({
      ...file,
      saved: action === 'save' && (!skills || skills.includes(file.skill)),
    }));
    return { ...repair };
  }

  /** The agent is done after a while. */
  private now(repair: CodingRepair): CodingRepair {
    if (repair.state === 'working' && Date.now() - Date.parse(repair.started_at) >= this.takesMs) {
      repair.state = 'ready';
      repair.says = SAYS[repair.kind](repair.skills.length);
      if (repair.kind === 'line') {
        const isWrong = repair.claim?.includes('failing_command');
        repair.line = isWrong ? RIGHT_COMMAND : LINE;
        if (isWrong) repair.says = SAYS_RIGHT;
      }
      if (repair.kind === 'new_skill') repair.skills = [NEW_SKILL.skill];
      repair.ended_at = new Date().toISOString();
    }
    return repair.state === 'working' ? { ...repair, files: [] } : repair;
  }
}
