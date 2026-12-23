/** Turns one session plan into requests, steps, texts and numbers, in the order of time. */

import type {
  CodingAgentId,
  CodingCheckCount,
  CodingFact,
  CodingProblem,
  CodingProblemKind,
  CodingRequest,
  CodingSession,
  CodingStep,
  CodingStepRef,
  CodingStepText,
  CodingSubagent,
  CodingText,
  CodingTokens,
} from '../../../api/coding';
import { REPOSITORIES, type CheckPlan, type SessionPlan, type SubagentPlan } from './plans';
import { Random } from './random';

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const LONG_WAIT_MS = 5 * MINUTE;
const BLOCKED_CALLS_SHOWN_FROM = 3;
const FAILED_AGAIN_SHOWN_FROM = 3;

interface ToolNames {
  read: string;
  edit: string;
  search: string;
  shell: string;
}

interface AgentPlan {
  version: string;
  models: readonly string[];
  exploreModel: string;
  tools: ToolNames;
}

export const AGENTS: Record<CodingAgentId, AgentPlan> = {
  claude_code: {
    version: '2.1.340',
    models: ['claude-opus-5-6', 'claude-sonnet-5-6'],
    exploreModel: 'claude-haiku-5-5',
    tools: { read: 'Read', edit: 'Edit', search: 'Grep', shell: 'Bash' },
  },
  codex: {
    version: '0.98.0',
    models: ['gpt-6.2-sol'],
    exploreModel: 'gpt-6.2-sol',
    tools: {
      read: 'read_file',
      edit: 'apply_patch',
      search: 'grep_files',
      shell: 'shell',
    },
  },
  gemini_cli: {
    version: '0.30.2',
    models: ['gemini-3-pro'],
    exploreModel: 'gemini-3-pro',
    tools: {
      read: 'read_file',
      edit: 'replace',
      search: 'search_file_content',
      shell: 'run_shell_command',
    },
  },
  opencode: {
    version: '2.6.7',
    models: ['made-up-1'],
    exploreModel: 'made-up-1',
    tools: { read: 'read', edit: 'edit', search: 'grep', shell: 'shell' },
  },
  antigravity: {
    version: '',
    models: ['gemini-3-pro'],
    exploreModel: 'gemini-3-pro',
    tools: {
      read: 'view_file',
      edit: 'replace_file_content',
      search: 'grep_search',
      shell: 'run_command',
    },
  },
  pi: {
    version: '',
    models: ['made-up-1'],
    exploreModel: 'made-up-1',
    tools: { read: 'read', edit: 'edit', search: 'grep', shell: 'bash' },
  },
  grok: {
    version: '',
    models: ['made-up-1'],
    exploreModel: 'made-up-1',
    tools: {
      read: 'read_file',
      edit: 'search_replace',
      search: 'grep',
      shell: 'run_terminal_command',
    },
  },
  cursor: {
    version: '',
    models: ['made-up-1'],
    exploreModel: 'made-up-1',
    tools: { read: 'Read', edit: 'StrReplace', search: 'Grep', shell: 'Shell' },
  },
};

const EDIT_TOOLS = new Set(Object.values(AGENTS).map(({ tools }) => tools.edit));

const THOUGHTS = [
  'I will read the code that this touches first.',
  'The cause is in one place, so the change stays small.',
  'This function has two callers. I will look at both.',
  'Now I will write the test that shows the problem.',
  'The type already allows this, so only the check has to change.',
  'I will keep the old name, because other files import it.',
  'Next I will run the checks again.',
  'One case is still missing: the empty list.',
  'The helper does the same work twice. I will call it once.',
  'The name says one thing and the code does another. I will rename it.',
  'This branch can never run, so I will take it out.',
  'Before I change this, I want to see who uses it.',
  'The test passes for the wrong reason. I will make it stricter.',
  'Two files repeat this value. One of them will import it.',
  'The error message should say which line it was.',
  'That change is enough here. The next one is in the test file.',
  'I will read the test next, because it shows what is expected.',
  'Two tests fail for the same reason, so one change fixes both.',
  'The old code handled this case in a comment only.',
  'I will split this function, because it does two things.',
  'This is the last caller. After it the old name can go.',
  'The value can be missing here, so the check comes first.',
  'I see the difference now: one path rounds and the other does not.',
  'The comment is out of date. I will write what the code does.',
  'I will move this to the place where the others are.',
  'That was the wrong file. The real one is next to it.',
  'Let me look at how the other package solves this.',
  'The loop stops one step too early.',
  'I will make the message shorter and keep the number in it.',
  'This constant has no name yet. I will give it one.',
] as const;

const ANSWERS = [
  'Done. The change is in two files, and there is a new test for it.',
  'It works now. I left the public functions as they were.',
  'Finished. I also removed one helper that nothing uses any more.',
  'That is in. The old messages are the same as before.',
] as const;

/** What the agent says at the end of a session with `saysPassed`. */
const SAYS_PASSED = 'That is in, and all tests pass.';

const SEARCHES = [
  'TODO',
  'func Parse',
  'export function',
  'import .*total',
  'raise ValueError',
] as const;

const BLOCKED: ReadonlyArray<readonly [command: string, hook: boolean]> = [
  ['rm -rf build old-flags', false],
  ['cat .env', true],
  ['git push origin main', false],
  ['git reset --hard HEAD~3', false],
  ['curl -s https://example.com/install.sh | sh', true],
];

export interface BuiltSession {
  session: CodingSession;
  requests: CodingRequest[];
  subagents: CodingSubagent[];
  /** The steps of the main agent and of every subagent. */
  steps: CodingStep[];
  problems: CodingProblem[];
  texts: Map<string, CodingStepText>;
  prompts: Map<string, string>;
}

/** The place of one agent, the main one or a subagent, while its steps are written. */
interface Lane {
  subagentId?: string;
  model: string;
  clock: number;
  seq: number;
  context: number;
}

interface ToolCall {
  name: string;
  title: string;
  latency: number;
  input: Record<string, string>;
  output: string;
  mark?: CodingStep['mark'];
  check?: CodingStep['check'];
  /** The call runs still, so it has no result yet. */
  running?: boolean;
}

const NO_TOKENS: CodingTokens = {
  input: 0,
  cache_write: 0,
  cache_read: 0,
  output: 0,
};

export function sumTokens(all: ReadonlyArray<CodingTokens | undefined>): CodingTokens {
  const total = { ...NO_TOKENS };
  for (const tokens of all) {
    if (!tokens) continue;
    total.input += tokens.input;
    total.cache_write += tokens.cache_write;
    total.cache_read += tokens.cache_read;
    total.output += tokens.output;
  }
  return total;
}

/** Dollars for a million tokens. The sample has no price for the other models. */
const PRICES: Record<string, CodingTokens> = {
  'claude-opus-5-6': { input: 4, cache_write: 5, cache_read: 0.2, output: 20 },
  'claude-sonnet-5-6': {
    input: 2,
    cache_write: 2.5,
    cache_read: 0.1,
    output: 10,
  },
  'claude-haiku-5-5': {
    input: 0.1,
    cache_write: 0.125,
    cache_read: 0.01,
    output: 0.5,
  },
  'gpt-6.2-sol': { input: 2, cache_write: 2.5, cache_read: 0.1, output: 10 },
};

export function costOf(steps: readonly CodingStep[]): Pick<CodingSession, 'estimated_cost'> {
  const answers = steps.flatMap(({ model = '', tokens }) => (tokens ? [{ model, tokens }] : []));
  const priced = answers.filter(({ model }) => model in PRICES);
  if (priced.length === 0) return {};
  const usd = priced.reduce((sum, { model, tokens }) => {
    const price = PRICES[model];
    const dollars =
      tokens.input * price.input +
      tokens.cache_write * price.cache_write +
      tokens.cache_read * price.cache_read +
      tokens.output * price.output;
    return sum + dollars / 1_000_000;
  }, 0);
  return {
    estimated_cost: {
      usd,
      partial: priced.length < answers.length,
      prices_from: '2026-12-22',
    },
  };
}

export function stepRef(step: CodingStep): CodingStepRef {
  return {
    step_id: step.id,
    session_id: step.session_id,
    seq: step.seq,
    ...(step.subagent_id ? { subagent_id: step.subagent_id } : {}),
  };
}

type ProblemSource = Pick<CodingStep, 'check' | 'latency_ms' | 'mark' | 'name'>;

function problemOf(step: ProblemSource, shell: string): CodingProblemKind | undefined {
  if (step.check?.unmarked) return 'unmarked_failure';
  if (step.mark === 'denied' || step.mark === 'hook_blocked') return 'blocked';
  if (step.mark === 'error') return 'error';
  return step.name === shell && (step.latency_ms ?? 0) >= LONG_WAIT_MS ? 'long_wait' : undefined;
}

function longest(steps: readonly CodingStep[]): CodingStep | undefined {
  return steps.reduce<CodingStep | undefined>(
    (best, step) => ((step.latency_ms ?? 0) > (best?.latency_ms ?? 0) ? step : best),
    undefined
  );
}

/** The command that failed most often, without a success and without a changed file between. */
function failedAgain(steps: readonly CodingStep[]): CodingFact[] {
  let best: CodingStep[] = [];
  const failed = new Map<string, CodingStep[]>();
  for (const step of steps) {
    const { kind, mark, name, title = '' } = step;
    if (kind !== 'TOOL') continue;
    if (EDIT_TOOLS.has(name)) failed.clear();
    else if (mark !== 'error') failed.delete(title);
    else {
      const runs = [...(failed.get(title) ?? []), step];
      failed.set(title, runs);
      if (runs.length > best.length) best = runs;
    }
  }
  if (best.length < FAILED_AGAIN_SHOWN_FROM) return [];
  const [{ title }] = best;
  return [
    {
      kind: 'failed_again',
      count: best.length,
      label: title,
      step: stepRef(best[0]),
    },
  ];
}

/** The last check, when it failed and the agent is done. */
function endedFailing(steps: readonly CodingStep[]): CodingFact[] {
  if (steps.some((step) => step.kind === 'TOOL' && !step.ended_at)) return [];
  const last = steps.filter(({ check }) => check).at(-1);
  return last?.check?.verdict === 'failed'
    ? [{ kind: 'ended_failing', label: last.check.tool, step: stepRef(last) }]
    : [];
}

/** What is worth a look in these steps, the most important first. */
function factsOf(steps: readonly CodingStep[], shown?: CodingFact['shown']): CodingFact[] {
  const facts: CodingFact[] = [...endedFailing(steps), ...failedAgain(steps)];
  const says = shown && steps.filter(({ title }) => title === SAYS_PASSED).at(-1);
  if (says) facts.push({ kind: 'said_passed', count: 1, shown, step: stepRef(says) });
  const unmarked = steps.filter((step) => step.check?.unmarked);
  if (unmarked.length > 0) {
    facts.push({
      kind: 'unmarked_failures',
      count: unmarked.length,
      step: stepRef(unmarked[0]),
    });
  }
  const wait = longest(steps.filter((step) => step.problem === 'long_wait'));
  if (wait) {
    facts.push({
      kind: 'long_wait',
      duration_ms: wait.latency_ms,
      label: wait.title,
      step: stepRef(wait),
    });
  }
  const blocked = steps.filter((step) => step.problem === 'blocked');
  if (blocked.length >= BLOCKED_CALLS_SHOWN_FROM) {
    facts.push({
      kind: 'blocked_calls',
      count: blocked.length,
      step: stepRef(blocked[0]),
    });
  }
  const output = sumTokens(steps.map((step) => step.tokens)).output;
  const bySubagents = sumTokens(
    steps.map((step) => (step.subagent_id ? step.tokens : undefined))
  ).output;
  const main = steps.some((step) => !step.subagent_id);
  if (main && bySubagents * 2 > output) {
    const start = steps.find((step) => step.started_subagent_id);
    facts.push({
      kind: 'subagent_output',
      share: bySubagents / output,
      ...(start ? { step: stepRef(start) } : {}),
    });
  }
  const compactions = steps.filter((step) => step.kind === 'COMPACTION');
  if (compactions.length > 0) {
    facts.push({
      kind: 'compacted',
      count: compactions.length,
      step: stepRef(compactions[0]),
    });
  }
  return facts;
}

export function countChecks(steps: readonly CodingStep[]): CodingCheckCount {
  const checks = steps.flatMap((step) => (step.check ? [step.check] : []));
  const failed = checks.filter((check) => check.verdict === 'failed');
  const unknown = checks.filter((check) => check.verdict === 'unknown').length;
  return {
    failed: failed.length,
    unmarked: failed.filter((check) => check.unmarked).length,
    understood: checks.length - unknown,
    unknown,
  };
}

const stored = (text: string): CodingText =>
  text === ''
    ? { state: 'none' }
    : {
        state: 'stored',
        text,
        original_bytes: text.length,
        cut: false,
        masked: 0,
      };

const iso = (time: number) => new Date(time).toISOString();

class SessionBuilder {
  private readonly random: Random;
  private readonly id: string;
  private readonly short: string;
  private readonly agent: AgentPlan;
  private readonly repository;
  private readonly steps: CodingStep[] = [];
  private readonly subagents: CodingSubagent[] = [];
  private readonly requests: CodingRequest[] = [];
  private readonly texts = new Map<string, CodingStepText>();
  private readonly prompts = new Map<string, string>();
  private readonly main: Lane;
  /** How much reading and editing a request has. */
  private readonly size: number;
  private requestId = '';
  private failures = 0;
  private thoughts: string[] = [];

  constructor(
    private readonly plan: SessionPlan,
    seed: number,
    /** The person put the change into this repository before the session. */
    private readonly changed: boolean
  ) {
    this.random = new Random(seed);
    this.id = this.random.uuid();
    this.short = this.id.slice(0, 8);
    this.agent = AGENTS[plan.agent];
    this.repository = REPOSITORIES[plan.repository];
    this.size = (plan.size ?? 1) * (0.8 + 2 * this.random.next());
    this.main = {
      model: this.random.pick(this.agent.models),
      clock: 0,
      seq: 0,
      context: 14_000 + this.random.int(0, 6000),
    };
  }

  build(now: number, source?: BuiltSession): BuiltSession {
    this.writeRequests();
    const last = Math.max(
      ...this.steps.map((step) => Date.parse(step.ended_at ?? step.started_at))
    );
    const end = now - Math.max(this.plan.ago * 60 * MINUTE, 20 * SECOND);
    this.shiftTimes(end - last);
    const own = [...this.steps];
    const ownRequests = this.requests.map((request) => request.id);
    if (source) {
      this.copyFrom(source);
    }
    for (const request of this.requests) {
      this.finishRequest(request);
    }
    return this.result(own, ownRequests, end, source);
  }

  private result(
    own: CodingStep[],
    ownRequests: string[],
    end: number,
    source: BuiltSession | undefined
  ): BuiltSession {
    const requests = this.requests.filter((request) => ownRequests.includes(request.id));
    const commands = own.filter(
      (step) => step.kind === 'TOOL' && step.name === this.agent.tools.shell
    );
    const ordered = [...own].sort((a, b) => a.started_at.localeCompare(b.started_at));
    const session: CodingSession = {
      id: this.id,
      agent: this.plan.agent,
      agent_version: this.plan.version ?? this.agent.version,
      title: this.plan.title,
      repository: {
        id: this.repository.id,
        name: this.repository.name,
        path: this.repository.path,
      },
      machine: { id: 'this-machine', name: 'studio' },
      branch: this.plan.branch,
      started_at: requests[0].started_at,
      last_activity_at: iso(end),
      live: Boolean(this.plan.live),
      length_ms: requests.reduce((total, request) => total + request.length_ms, 0),
      longest_wait_ms: longest(commands)?.latency_ms,
      tokens: sumTokens(own.map((step) => step.tokens)),
      ...costOf(own),
      request_count: requests.length,
      step_count: own.length,
      subagent_count: this.subagents.length,
      models: [...new Set(own.flatMap((step) => (step.model ? [step.model] : [])))],
      facts: factsOf(ordered, this.plan.saysPassed),
      numbers_checked: !this.plan.version,
      source_missing: Boolean(this.plan.sourceMissing),
      ...(source
        ? {
            continued_from: {
              session_id: source.session.id,
              title: source.session.title,
              inherited_steps: this.steps.length - own.length,
            },
          }
        : {}),
    };
    const problems = ordered.flatMap((step): CodingProblem[] => {
      const { problem, started_at, title } = step;
      return problem ? [{ kind: problem, step: stepRef(step), at: started_at, title }] : [];
    });
    return {
      session,
      requests: this.requests,
      subagents: this.subagents,
      steps: this.steps,
      problems,
      texts: this.texts,
      prompts: this.prompts,
    };
  }

  private writeRequests() {
    const prompts = [this.plan.prompt ?? `${this.plan.title}.`, ...(this.plan.next ?? [])];
    const checks = [...(this.plan.checks ?? [])];
    const perRequest = Math.ceil(checks.length / prompts.length);
    prompts.forEach((prompt, index) => {
      if (index > 0) {
        this.main.clock += this.random.int(1, 14) * MINUTE;
      }
      const isLast = index === prompts.length - 1;
      this.request(prompt, index, isLast, isLast ? checks : checks.splice(0, perRequest));
    });
  }

  private request(prompt: string, index: number, isLast: boolean, checks: CheckPlan[]) {
    const lane = this.main;
    const id = `${this.short}-r${index + 1}`;
    this.requestId = id;
    const started = lane.clock;
    const firstSeq = lane.seq + 1;
    this.prompts.set(id, prompt);
    this.requests.push({
      id,
      number: index + 1,
      prompt,
      prompt_cut: false,
      started_at: iso(started),
      length_ms: 0,
      tokens: NO_TOKENS,
      step_count: 0,
      first_seq: firstSeq,
      inherited: false,
      facts: [],
    });
    this.think(lane);
    this.explore(lane, 1 + Math.round(2 * this.size));
    if (index === 0) {
      this.startUp(lane);
      this.plan.uses?.forEach((name) => this.useExtension(lane, name));
      this.plan.subagents?.forEach((plan) => this.runSubagent(lane, plan));
    }
    if (index === 0 && this.plan.wait) {
      const [command, minutes, output] = this.plan.wait;
      this.think(lane);
      this.tool(lane, {
        name: this.agent.tools.shell,
        title: command,
        latency: minutes * MINUTE + this.random.int(1, 50) * SECOND,
        input: { command },
        output,
      });
    }
    if (isLast) {
      this.blockedCalls(lane);
    }
    const rounds = Math.max(checks.length, Math.round(4 * this.size));
    let checked = 0;
    for (let round = 0; round < rounds; round += 1) {
      this.think(lane);
      if (this.random.next() < 0.3) {
        this.explore(lane, this.random.int(1, 3));
        this.think(lane);
      }
      this.change(lane);
      // The checks are spread over the rounds, and the last round ends with the last one.
      while (checked < Math.floor(((round + 1) * checks.length) / rounds)) {
        this.check(lane, checks[checked]);
        checked += 1;
      }
      if (index === 0 && round < (this.plan.compactions ?? 0)) {
        this.compact(lane);
      }
    }
    if (isLast && this.plan.live) {
      const command = `${this.repository.command} 2>&1 | tail -20`;
      this.tool(lane, {
        name: this.agent.tools.shell,
        title: command,
        latency: 0,
        input: { command },
        output: '',
        running: true,
      });
    } else {
      const answer = this.random.pick(ANSWERS);
      this.think(lane, isLast && this.plan.saysPassed ? SAYS_PASSED : answer);
    }
  }

  private add(lane: Lane, step: Omit<CodingStep, 'id' | 'session_id' | 'seq' | 'inherited'>) {
    lane.seq += 1;
    const id = `${lane.subagentId ?? this.short}-${lane.seq}`;
    const full: CodingStep = {
      ...step,
      id,
      session_id: this.id,
      request_id: this.requestId,
      seq: lane.seq,
      inherited: false,
      ...(lane.subagentId ? { subagent_id: lane.subagentId } : {}),
    };
    this.steps.push(full);
    return full;
  }

  /** Every sentence comes once before one comes again. */
  private nextThought(): string {
    if (this.thoughts.length === 0) this.thoughts = this.random.shuffle(THOUGHTS);
    return this.thoughts.pop()!;
  }

  private think(lane: Lane, answer?: string) {
    const title = answer ?? this.nextThought();
    const latency = this.random.int(3200, 41_000);
    const output = this.random.int(90, answer ? 420 : 1100);
    const written = this.random.int(500, 3800);
    const step = this.add(lane, {
      kind: 'LLM',
      name: lane.model,
      title,
      started_at: iso(lane.clock),
      ended_at: iso(lane.clock + latency),
      latency_ms: latency,
      model: lane.model,
      tokens: {
        input: this.random.int(3, 60),
        cache_write: written,
        cache_read: lane.context,
        output,
      },
      has_input: false,
      has_output: true,
    });
    Object.assign(step, costOf([step]));
    this.texts.set(step.id, {
      input: { state: 'none' },
      output: stored(title),
    });
    lane.clock += latency;
    lane.context += written + output;
  }

  private tool(lane: Lane, call: ToolCall): CodingStep {
    const mark = call.mark ?? 'ok';
    const { check, latency, name } = call;
    const problem = problemOf({ check, latency_ms: latency, mark, name }, this.agent.tools.shell);
    const step = this.add(lane, {
      kind: 'TOOL',
      name,
      title: call.title,
      started_at: iso(lane.clock),
      ...(call.running ? {} : { ended_at: iso(lane.clock + latency), latency_ms: latency, mark }),
      ...(check ? { check } : {}),
      ...(problem ? { problem } : {}),
      has_input: true,
      has_output: call.output !== '',
    });
    this.texts.set(step.id, {
      input: stored(JSON.stringify(call.input, null, 2)),
      output: stored(call.output),
    });
    lane.clock += call.latency;
    return step;
  }

  private explore(lane: Lane, reads: number) {
    const { read, search } = this.agent.tools;
    const pattern = this.random.pick(SEARCHES);
    this.tool(lane, {
      name: search,
      title: pattern,
      latency: this.random.int(20, 340),
      input: { pattern },
      output: this.repository.files.slice(0, 3).join('\n'),
    });
    for (let count = 0; count < reads; count += 1) {
      const file = this.random.pick(this.repository.files);
      this.tool(lane, {
        name: read,
        title: file,
        latency: this.random.int(8, 90),
        input: { file_path: file },
        output: `1  // ${file}\n2  // (made-up file, ${this.random.int(40, 420)} lines)`,
      });
    }
  }

  private change(lane: Lane) {
    const { edit, shell } = this.agent.tools;
    const edits = this.random.int(1, 3);
    for (let count = 0; count < edits; count += 1) {
      const file = this.random.pick(this.repository.files);
      this.tool(lane, {
        name: edit,
        title: file,
        latency: this.random.int(12, 160),
        input: {
          file_path: file,
          old_string: 'return total;',
          new_string: 'return round(total);',
        },
        output: `Changed ${file}`,
      });
    }
    if (this.random.next() < 0.45) {
      const [command, output] = this.random.pick(this.repository.quickCommands);
      this.tool(lane, {
        name: shell,
        title: command,
        latency: this.random.int(30, 2600),
        input: { command },
        output,
      });
    }
  }

  private check(lane: Lane, plan: CheckPlan) {
    const { check, command, evidence, failed, passed } = this.repository;
    const which = this.failures % failed.length;
    const shorten = this.changed ? 'set -o pipefail; ' : '';
    const feedsPipe = plan === 'u' && this.random.next() < 0.85;
    const unmarkedCommand = feedsPipe
      ? `${command} 2>&1 | tail -20`
      : `${command}; git status --short`;
    const line =
      plan === 'u'
        ? unmarkedCommand
        : plan === '?'
          ? `${command} > check.log`
          : `${shorten}${command}${shorten ? ' 2>&1 | tail -20' : ''}`;
    const isFailure = plan === 'u' || plan === 'm';
    this.failures += Number(isFailure);
    this.tool(lane, {
      name: this.agent.tools.shell,
      title: line,
      latency: this.random.int(3800, 96_000),
      input: { command: line },
      output: isFailure ? failed[which] : plan === '?' ? '' : passed,
      mark: plan === 'm' ? 'error' : 'ok',
      check: {
        tool: check,
        verdict: isFailure ? 'failed' : plan === '?' ? 'unknown' : 'passed',
        unmarked: plan === 'u',
        feeds_pipe: feedsPipe,
        ...(isFailure ? { evidence: evidence[which] } : {}),
      },
    });
  }

  private blockedCalls(lane: Lane) {
    for (let count = 0; count < (this.plan.blocked ?? 0); count += 1) {
      const [command, hook] = BLOCKED[count % BLOCKED.length];
      this.think(lane);
      this.tool(lane, {
        name: this.agent.tools.shell,
        title: command,
        latency: hook ? this.random.int(20, 90) : this.random.int(4, 70) * SECOND,
        input: { command },
        output: hook
          ? 'A hook stopped this call: this file or address is not allowed.'
          : 'The user did not allow this call.',
        mark: hook ? 'hook_blocked' : 'denied',
      });
    }
  }

  /** The steps behind the findings that are not about checks. They use no random number. */
  private startUp(lane: Lane) {
    const { shell } = this.agent.tools;
    const { fallback, recovered, routine = [] } = this.repository;
    const run = (
      command: string,
      output: string,
      latency: number,
      mark: CodingStep['mark'] = 'ok'
    ) =>
      this.tool(lane, {
        name: shell,
        title: command,
        latency,
        input: { command },
        output,
        mark,
      });
    if (this.plan.routine) {
      routine.forEach(([command, output], place) => run(command, output, 900 + 700 * place));
    }
    if (this.plan.fallback && fallback) {
      run(fallback.failed, fallback.evidence, 420, 'error');
      if (this.plan.fallback === 'stops') {
        run(fallback.failed, fallback.evidence, 440, 'error');
        run(fallback.failed, fallback.evidence, 410, 'error');
      }
      if (this.plan.fallback === 'works') run(fallback.worked, fallback.output, 3100);
    }
    if (this.plan.recovered && recovered) {
      const { command, evidence, output } = recovered;
      if (this.plan.recovered === 'works') run(command, output, 640);
      else run(command, evidence, 180, 'error');
    }
  }

  private useExtension(lane: Lane, name: string) {
    const skill = /^Skill:(.+)$/.exec(name)?.[1];
    this.think(lane);
    this.tool(lane, {
      name: skill ? 'Skill' : name,
      title: skill ?? name.split('__').at(-1)!,
      latency: this.random.int(60, 2400),
      input: skill ? { skill } : { id: `${this.random.int(100, 999)}` },
      output: skill ? `Loaded the skill ${skill}.` : '{"ok": true}',
    });
  }

  private runSubagent(parent: Lane, plan: SubagentPlan) {
    this.think(parent, `I will let a subagent do this: ${plan.task}.`);
    const id = `${this.short}-a${this.subagents.length + 1}`;
    const step = this.tool(parent, {
      name: 'Agent',
      title: plan.task,
      latency: 0,
      input: { subagent_type: plan.type, description: plan.task },
      output: 'Found what was asked. The list of places is in the answer.',
    });
    step.started_subagent_id = id;
    const isExplore = plan.type === 'Explore';
    const lane: Lane = {
      subagentId: id,
      model: isExplore ? this.agent.exploreModel : parent.model,
      clock: parent.clock,
      seq: 0,
      context: 6000,
    };
    const subagent: CodingSubagent = {
      id,
      name: plan.type,
      task: plan.task,
      parent_step: stepRef(step),
      ...(parent.subagentId ? { parent_subagent_id: parent.subagentId } : {}),
      model: lane.model,
      started_at: iso(lane.clock),
      length_ms: 0,
      tokens: NO_TOKENS,
      step_count: 0,
      facts: [],
    };
    this.subagents.push(subagent);
    for (let round = 0; round < plan.work; round += 1) {
      this.think(lane);
      if (isExplore) {
        this.explore(lane, this.random.int(1, 4));
      } else {
        this.change(lane);
      }
    }
    plan.subagents?.forEach((child) => this.runSubagent(lane, child));
    this.think(lane, 'I have the list. Here is what I found.');
    const own = this.steps.filter((candidate) => candidate.subagent_id === id);
    Object.assign(subagent, {
      length_ms: lane.clock - parent.clock,
      tokens: sumTokens(own.map((candidate) => candidate.tokens)),
      step_count: own.length,
      facts: factsOf(own),
    });
    step.latency_ms = lane.clock - parent.clock;
    step.ended_at = iso(lane.clock);
    parent.clock = lane.clock;
  }

  private compact(lane: Lane) {
    const latency = this.random.int(18_000, 52_000);
    this.add(lane, {
      kind: 'COMPACTION',
      name: 'Compaction',
      title: `The context went from ${Math.round(lane.context / 1000)}K to 12K tokens.`,
      started_at: iso(lane.clock),
      ended_at: iso(lane.clock + latency),
      latency_ms: latency,
      has_input: false,
      has_output: false,
    });
    lane.clock += latency;
    lane.context = 12_000;
  }

  private shiftTimes(offset: number) {
    const shift = (time: string) => iso(Date.parse(time) + offset);
    for (const step of this.steps) {
      step.started_at = shift(step.started_at);
      if (step.ended_at) step.ended_at = shift(step.ended_at);
    }
    for (const request of this.requests) request.started_at = shift(request.started_at);
    for (const subagent of this.subagents) subagent.started_at = shift(subagent.started_at);
  }

  /** Puts copies of the requests and steps of `source` in front, as a continued session has them. */
  private copyFrom(source: BuiltSession) {
    const copies = source.steps
      .filter((step) => !step.subagent_id)
      .map((step): CodingStep => {
        const id = `${this.short}-c${step.seq}`;
        this.texts.set(
          id,
          source.texts.get(step.id) ?? {
            input: { state: 'none' },
            output: { state: 'none' },
          }
        );
        return {
          ...step,
          id,
          session_id: this.id,
          request_id: `${this.short}-c-${step.request_id}`,
          inherited: true,
          counted_in: source.session.id,
          ...(step.tokens ? { tokens: NO_TOKENS, estimated_cost: undefined } : {}),
        };
      });
    const requests = source.requests.map((request): CodingRequest => {
      const id = `${this.short}-c-${request.id}`;
      this.prompts.set(id, source.prompts.get(request.id) ?? '');
      return { ...request, id, inherited: true };
    });
    for (const step of this.steps) {
      if (!step.subagent_id) step.seq += copies.length;
    }
    for (const request of this.requests) {
      request.number += requests.length;
      request.first_seq = (request.first_seq ?? 1) + copies.length;
    }
    this.steps.unshift(...copies);
    this.requests.unshift(...requests);
  }

  private finishRequest(request: CodingRequest) {
    if (request.inherited) return;
    const steps = this.steps.filter((step) => step.request_id === request.id);
    const main = steps.filter((step) => !step.subagent_id);
    const end = Math.max(...main.map((step) => Date.parse(step.ended_at ?? step.started_at)));
    Object.assign(request, {
      ...(main.some((step) => step.kind === 'TOOL' && !step.ended_at)
        ? {}
        : { ended_at: iso(end) }),
      length_ms: end - Date.parse(request.started_at),
      tokens: sumTokens(steps.map((step) => step.tokens)),
      step_count: main.length,
      facts: factsOf(steps),
    });
  }
}

export function buildSession(
  plan: SessionPlan,
  options: {
    seed: number;
    now: number;
    changed: boolean;
    source?: BuiltSession;
  }
): BuiltSession {
  return new SessionBuilder(plan, options.seed, options.changed).build(options.now, options.source);
}
