/**
 * The coding agents API on made-up data. It keeps the consent, the settings and the decisions
 * in memory, so every page of the section works by click before the server has the data.
 */

import type {
  CodingAgentHealth,
  CodingAgentId,
  CodingApi,
  CodingComparison,
  CodingDecisionRequest,
  CodingExtension,
  CodingFacetValue,
  CodingFactKind,
  CodingFinding,
  CodingFindingDetail,
  CodingSession,
  CodingSessionsQuery,
  CodingSessionSort,
  CodingStatus,
  CodingStep,
  CodingText,
} from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { APPLIED_CHANGES, LISTED_EXTENSIONS, REPOSITORIES, SESSION_PLANS } from './plans';
import { AGENTS, buildSession, countChecks, stepRef, type BuiltSession } from './sessionBuilder';

const HOUR = 3_600_000;
/** A problem is a finding when it came back this often, in at least two sessions. */
const FINDING_CASES = 3;
const FINDING_SESSIONS = 2;
/** So many failed checks make a comparison of before and after worth something. */
const COMPARISON_CHECKS = 20;
/** The largest page that the contract allows. */
const MAX_LIMIT = 200;

export const CHANGE_TEXT =
  'For tests, builds and lint: start the command with `set -o pipefail`, put no other command after it, and shorten the output only with `tail`.';

const INSTRUCTION_FILES: Record<CodingAgentId, string> = {
  claude_code: 'CLAUDE.md',
  codex: 'AGENTS.md',
  gemini_cli: 'GEMINI.md',
};

const SORT_VALUES: Record<CodingSessionSort, (session: CodingSession) => number> = {
  last_activity: (session) => Date.parse(session.last_activity_at),
  length: (session) => session.length_ms,
  output_tokens: (session) => session.tokens.output,
  longest_wait: (session) => session.longest_wait_ms ?? 0,
};

const FACT_KINDS: readonly CodingFactKind[] = [
  'unmarked_failures',
  'long_wait',
  'blocked_calls',
  'subagent_output',
  'compacted',
];

interface FindingGroup {
  id: string;
  agent: CodingAgentId;
  check: string;
  entries: ReadonlyArray<{ built: BuiltSession; step: CodingStep }>;
}

export interface SampleApiOptions {
  now?: number;
  /** The first visit, before the person lets Continua read the sessions. */
  firstVisit?: boolean;
  /** How long each answer of the import takes. */
  importTickMs?: number;
}

export function createSampleApi(options: SampleApiOptions = {}): CodingApi {
  return new SampleApi(options);
}

class SampleApi implements CodingApi {
  private readonly now: number;
  private readonly importTickMs: number;
  /** Built at the first question, so a page that needs only the status stays quick. */
  private sessions?: BuiltSession[];
  private status: CodingStatus;
  private importStartedAt = 0;
  private readonly decisions = new Map<string, CodingFinding['decision']>();

  constructor({ now = Date.now(), firstVisit = false, importTickMs = 90 }: SampleApiOptions) {
    this.now = now;
    this.importTickMs = importTickMs;
    for (const change of APPLIED_CHANGES) {
      const repository = REPOSITORIES[change.repository];
      this.decisions.set(findingId(repository.id, change.agent, repository.check), {
        state: 'applied',
        decided_at: new Date(now - change.hoursAgo * HOUR).toISOString(),
      });
    }
    this.status = {
      state: 'consent_needed',
      agents: [
        {
          agent: 'claude_code',
          found: true,
          consented: false,
          folder: '~/.claude/projects',
          files: 61,
          bytes: 48_300_000,
          deletes_after_days: 30,
        },
        {
          agent: 'codex',
          found: true,
          consented: false,
          folder: '~/.codex/sessions',
          files: 12,
          bytes: 9_700_000,
        },
        {
          agent: 'gemini_cli',
          found: true,
          consented: false,
          folder: '~/.gemini/tmp',
          files: 7,
          bytes: 3_100_000,
        },
      ],
      settings: { hide_text: false, keep_text_days: 90 },
    };
    if (!firstVisit) {
      this.finishImport(['claude_code', 'codex', 'gemini_cli']);
    }
  }

  private get built(): BuiltSession[] {
    this.sessions ??= buildAll(this.now);
    return this.sessions;
  }

  async getStatus(): Promise<CodingStatus> {
    if (this.status.state === 'importing' && this.status.import) {
      const { files_total } = this.status.import;
      const done = Math.min(
        files_total,
        Math.floor((Date.now() - this.importStartedAt) / this.importTickMs)
      );
      if (done >= files_total) {
        this.finishImport(this.consented());
      } else {
        this.status = {
          ...this.status,
          import: {
            ...this.status.import,
            files_done: done,
            sessions: Math.round((done / files_total) * this.visible().length),
          },
        };
      }
    }
    return structuredClone(this.status);
  }

  async giveConsent(body: Parameters<CodingApi['giveConsent']>[0]): Promise<CodingStatus> {
    const agents = this.status.agents.map((source) => ({
      ...source,
      consented: body.agents.includes(source.agent),
    }));
    this.importStartedAt = Date.now();
    this.status = {
      ...this.status,
      state: 'importing',
      agents,
      settings: {
        hide_text: body.hide_text ?? this.status.settings.hide_text,
        keep_text_days: body.keep_text_days ?? this.status.settings.keep_text_days,
      },
      import: {
        files_done: 0,
        files_total: agents.reduce(
          (total, source) => total + (source.consented ? source.files : 0),
          0
        ),
        sessions: 0,
        started_at: new Date().toISOString(),
      },
    };
    return structuredClone(this.status);
  }

  async updateSettings(body: Parameters<CodingApi['updateSettings']>[0]): Promise<CodingStatus> {
    this.status = { ...this.status, settings: { ...this.status.settings, ...body } };
    return structuredClone(this.status);
  }

  async deleteData(): Promise<void> {
    const { agents } = this.status;
    this.decisions.clear();
    this.sessions = undefined;
    this.status = {
      state: 'consent_needed',
      agents: agents.map((source) => ({ ...source, consented: false })),
      settings: { hide_text: false, keep_text_days: 90 },
    };
  }

  async listSessions(query: CodingSessionsQuery) {
    this.requireConsent();
    if ((query.limit ?? 0) > MAX_LIMIT) {
      throw new ApiError(400, 'invalid_request', `limit is at most ${MAX_LIMIT}.`);
    }
    const matching = (left?: keyof CodingSessionsQuery) =>
      this.visible()
        .map((built) => this.shown(built.session))
        .filter((session) => matches(session, left ? { ...query, [left]: undefined } : query));
    const value = SORT_VALUES[query.sort ?? 'last_activity'];
    const sessions = matching().sort((a, b) => value(b) - value(a));
    const offset = query.offset ?? 0;
    return {
      sessions: sessions.slice(offset, offset + (query.limit ?? 50)),
      total: sessions.length,
      facets: {
        agents: count(matching('agent').map((session) => ({ value: session.agent }))),
        repositories: count(
          matching('repository').map(({ repository }) => ({
            value: repository.id,
            label: repository.name,
          }))
        ),
        facts: FACT_KINDS.flatMap((kind): CodingFacetValue[] => {
          const total = matching('fact').filter((session) => hasFact(session, kind)).length;
          return total > 0 ? [{ value: kind, count: total }] : [];
        }),
      },
    };
  }

  async getSession(id: string) {
    const { session, requests, subagents, problems } = this.find(id);
    const hide = this.status.settings.hide_text;
    return {
      session: this.shown(session),
      requests: hide
        ? requests.map((request) => ({
            ...request,
            prompt: undefined,
            facts: withoutLabels(request.facts),
          }))
        : requests,
      subagents: hide ? subagents.map((subagent) => ({ ...subagent, task: undefined })) : subagents,
      problems: hide ? problems.map((problem) => ({ ...problem, title: undefined })) : problems,
      problem_total: problems.length,
    };
  }

  async deleteSession(id: string): Promise<void> {
    this.find(id);
    this.sessions = this.built.filter((built) => built.session.id !== id);
  }

  async listSteps(sessionId: string, query: Parameters<CodingApi['listSteps']>[1]) {
    const steps = this.find(sessionId).steps.filter(
      (step) =>
        step.subagent_id === query.subagent_id &&
        (!query.request_id || step.request_id === query.request_id) &&
        (!query.only || step.problem === query.only)
    );
    const rest = steps.filter((step) => step.seq > (query.after ?? 0));
    const page = rest.slice(0, query.limit ?? 200);
    return {
      steps: this.status.settings.hide_text ? page.map(withoutText) : page,
      total: steps.length,
      ...(page.length < rest.length ? { next_after: page.at(-1)!.seq } : {}),
    };
  }

  async getStepText(id: string) {
    const text = this.built.map((built) => built.texts.get(id)).find(Boolean);
    const none: CodingText = { state: 'none' };
    if (!text) return { input: none, output: none };
    return { input: this.shownText(text.input), output: this.shownText(text.output) };
  }

  async getRequestText(id: string): Promise<CodingText> {
    const prompt = this.built.map((built) => built.prompts.get(id)).find(Boolean);
    if (!prompt) throw notFound();
    return this.shownText({
      state: 'stored',
      text: prompt,
      original_bytes: prompt.length,
      cut: false,
      masked: 0,
    });
  }

  async listFindings() {
    this.requireConsent();
    const findings = this.groups()
      .map((group) => this.finding(group))
      .sort(
        (a, b) =>
          Number(b.decision.state === 'open') - Number(a.decision.state === 'open') ||
          b.last_seen_at.localeCompare(a.last_seen_at)
      );
    return { findings };
  }

  async getFinding(
    id: string,
    { limit = 50 }: { limit?: number } = {}
  ): Promise<CodingFindingDetail> {
    const group = this.group(id);
    const { decision } = this.finding(group);
    const hide = this.status.settings.hide_text;
    const cases = group.entries
      .filter(({ step }) => step.check?.unmarked)
      .sort((a, b) => b.step.started_at.localeCompare(a.step.started_at))
      .map(({ built, step }) => ({
        step: stepRef(step),
        at: step.started_at,
        feeds_pipe: Boolean(step.check?.feeds_pipe),
        after_change: isAfter(step, decision),
        ...(hide
          ? {}
          : {
              session_title: built.session.title,
              command: step.title,
              evidence: step.check?.evidence,
            }),
      }));
    return { finding: this.finding(group), cases: cases.slice(0, limit), case_total: cases.length };
  }

  async decideFinding(id: string, body: CodingDecisionRequest): Promise<CodingFinding> {
    const group = this.group(id);
    const reason = body.reason?.trim();
    if (body.state === 'rejected' && !reason) {
      throw new ApiError(400, 'invalid_request', 'A rejected finding needs a reason.');
    }
    this.decisions.set(
      id,
      body.state === 'open'
        ? { state: 'open' }
        : { state: body.state, decided_at: new Date().toISOString(), ...(reason ? { reason } : {}) }
    );
    return this.finding(group);
  }

  async listExtensions(query: { agent?: CodingAgentId; repository?: string }) {
    this.requireConsent();
    const sessions = this.visible().filter(({ session }) => matches(session, query));
    const keys = [...new Set(sessions.flatMap(({ session }) => LISTED_EXTENSIONS[session.agent]))];
    const extensions = keys
      .map((key) => extensionRow(key, sessions))
      .sort((a, b) => b.uses - a.uses || a.name.localeCompare(b.name));
    return { extensions, session_count: sessions.length };
  }

  async getHealth() {
    this.requireConsent();
    return {
      agents: this.status.agents
        .filter((source) => source.consented)
        .map((source) => this.agentHealth(source)),
      last_read_at: new Date(Date.now() - 2000).toISOString(),
    };
  }

  private agentHealth({ agent, files }: CodingStatus['agents'][number]): CodingAgentHealth {
    const built = this.built.filter(({ session }) => session.agent === agent);
    const steps = built.reduce((total, { session }) => total + session.step_count, 0);
    const versions = count(built.map(({ session }) => ({ value: session.agent_version ?? '' })));
    const unknown: CodingAgentHealth['unknown'] =
      agent === 'gemini_cli'
        ? [
            { level: 'record_type', name: 'plan_update', count: 41, first_version: '0.31.0' },
            { level: 'missing_field', name: 'usage.cached', count: 6, first_version: '0.31.0' },
          ]
        : agent === 'claude_code'
          ? [{ level: 'subtype', name: 'system/theme_note', count: 3, first_version: '2.1.340' }]
          : [];
    const records = steps * 3;
    return {
      agent,
      records,
      known_records: records - unknown.reduce((total, entry) => total + entry.count, 0),
      files_read: files,
      files_failed: 0,
      skipped_lines: agent === 'claude_code' ? 1 : 0,
      versions: versions.map(({ value, count: sessionCount }) => ({
        version: value,
        checked: value === AGENTS[agent].version,
        session_count: sessionCount,
      })),
      unknown,
    };
  }

  private consented(): CodingAgentId[] {
    return this.status.agents.filter((source) => source.consented).map((source) => source.agent);
  }

  private visible(): BuiltSession[] {
    const agents = this.consented();
    return this.built.filter(({ session }) => agents.includes(session.agent));
  }

  private finishImport(agents: readonly CodingAgentId[]) {
    const sources = this.status.agents.map((source) => ({
      ...source,
      consented: agents.includes(source.agent),
    }));
    const files = sources.reduce(
      (total, source) => total + (source.consented ? source.files : 0),
      0
    );
    const finished = new Date().toISOString();
    this.status = {
      ...this.status,
      state: 'ready',
      agents: sources,
      stored_bytes: 14_200_000,
      import: {
        files_done: files,
        files_total: files,
        // From the plans, because building all sessions only to count them takes time.
        sessions: SESSION_PLANS.filter((plan) => agents.includes(plan.agent)).length,
        started_at: this.status.import?.started_at ?? finished,
        finished_at: finished,
      },
    };
  }

  private requireConsent() {
    if (this.status.state === 'consent_needed') {
      throw new ApiError(409, 'consent_needed', 'Nobody has let Continua read the sessions yet.');
    }
  }

  private find(id: string): BuiltSession {
    const built = this.visible().find(({ session }) => session.id === id);
    if (!built) throw notFound();
    return built;
  }

  private shown(session: CodingSession): CodingSession {
    if (!this.status.settings.hide_text) return session;
    const { id } = session.repository;
    return {
      ...session,
      title: undefined,
      branch: undefined,
      repository: { id, name: `repository-${id.slice(2, 6)}` },
      facts: withoutLabels(session.facts),
    };
  }

  private shownText(text: CodingText): CodingText {
    return this.status.settings.hide_text && text.state === 'stored' ? { state: 'hidden' } : text;
  }

  private groups(): FindingGroup[] {
    const groups = new Map<
      string,
      { group: FindingGroup; entries: { built: BuiltSession; step: CodingStep }[] }
    >();
    for (const built of this.visible()) {
      for (const step of built.steps) {
        if (!step.check || step.inherited) continue;
        const { agent, repository } = built.session;
        const id = findingId(repository.id, agent, step.check.tool);
        const known = groups.get(id);
        if (known) {
          known.entries.push({ built, step });
        } else {
          const entries = [{ built, step }];
          groups.set(id, { group: { id, agent, check: step.check.tool, entries }, entries });
        }
      }
    }
    return [...groups.values()]
      .map(({ group }) => group)
      .filter(({ entries }) => {
        const cases = entries.filter(({ step }) => step.check?.unmarked);
        return (
          cases.length >= FINDING_CASES &&
          new Set(cases.map(({ built }) => built)).size >= FINDING_SESSIONS
        );
      });
  }

  private group(id: string): FindingGroup {
    const group = this.groups().find((candidate) => candidate.id === id);
    if (!group) throw notFound();
    return group;
  }

  private finding({ agent, check, entries, id }: FindingGroup): CodingFinding {
    const decision = this.decisions.get(id) ?? { state: 'open' as const };
    const steps = entries.map(({ step }) => step);
    const cases = entries.filter(({ step }) => step.check?.unmarked);
    const times = cases.map(({ step }) => step.started_at).sort();
    const { failed, unmarked } = countChecks(steps);
    return {
      id,
      kind: 'unmarked_failures',
      trial: true,
      agent,
      repository: this.shown(entries[0].built.session).repository,
      check,
      failed,
      unmarked,
      feeds_pipe: cases.filter(({ step }) => step.check?.feeds_pipe).length,
      session_count: new Set(cases.map(({ built }) => built)).size,
      first_seen_at: times[0],
      last_seen_at: times.at(-1)!,
      change: { text: CHANGE_TEXT, put_in: INSTRUCTION_FILES[agent] },
      decision,
      ...(decision.state === 'applied' ? { comparison: compare(steps, decision) } : {}),
    };
  }
}

function buildAll(now: number): BuiltSession[] {
  const built: BuiltSession[] = [];
  // From the oldest on, because a continued session needs the one before it.
  for (let index = SESSION_PLANS.length - 1; index >= 0; index -= 1) {
    const plan = SESSION_PLANS[index];
    const change = APPLIED_CHANGES.find(
      ({ agent, repository }) => agent === plan.agent && repository === plan.repository
    );
    built[index] = buildSession(plan, {
      seed: 7919 * (index + 1),
      now,
      changed: change !== undefined && plan.ago < change.hoursAgo,
      source: plan.continues === undefined ? undefined : built[plan.continues],
    });
  }
  return built;
}

const findingId = (repository: string, agent: string, check: string) =>
  `${repository}-${agent}-${check}`.replace(/[^a-z0-9]+/g, '-');

const notFound = () => new ApiError(404, 'not_found', 'Resource not found');

const isAfter = (step: CodingStep, decision: CodingFinding['decision']) =>
  decision.state === 'applied' && step.started_at > (decision.decided_at ?? '');

function compare(
  steps: readonly CodingStep[],
  decision: CodingFinding['decision']
): CodingComparison {
  const before = countChecks(steps.filter((step) => !isAfter(step, decision)));
  const after = countChecks(steps.filter((step) => isAfter(step, decision)));
  if (after.failed < COMPARISON_CHECKS) return { result: 'still_measuring', before, after };
  return { result: after.unmarked > 0 ? 'seen_again' : 'not_seen', before, after };
}

const hasFact = (session: CodingSession, kind: CodingFactKind) =>
  session.facts.some((fact) => fact.kind === kind);

function matches(session: CodingSession, query: CodingSessionsQuery): boolean {
  const text = [session.title, session.repository.name, session.branch, session.id]
    .join('\n')
    .toLowerCase();
  return (
    (!query.agent || session.agent === query.agent) &&
    (!query.repository || session.repository.id === query.repository) &&
    (!query.fact || hasFact(session, query.fact)) &&
    (!query.since || session.last_activity_at >= query.since) &&
    (!query.q || text.includes(query.q.toLowerCase()))
  );
}

function count(values: ReadonlyArray<{ value: string; label?: string }>): CodingFacetValue[] {
  const counts = new Map<string, CodingFacetValue>();
  for (const { value, label } of values) {
    const known = counts.get(value);
    counts.set(value, { value, ...(label ? { label } : {}), count: (known?.count ?? 0) + 1 });
  }
  return [...counts.values()].sort((a, b) => b.count - a.count);
}

const withoutLabels = (facts: CodingSession['facts']) =>
  facts.map((fact) => ({ ...fact, label: undefined }));

const withoutText = (step: CodingStep): CodingStep => ({
  ...step,
  title: undefined,
  ...(step.check ? { check: { ...step.check, evidence: undefined } } : {}),
});

function extensionRow(key: string, sessions: readonly BuiltSession[]): CodingExtension {
  const [group, name] = key.split(':');
  const isSkill = group === 'Skill';
  const isUse = (step: CodingStep) =>
    !step.inherited &&
    (isSkill
      ? step.name === 'Skill' && step.title === name
      : step.name.startsWith(`mcp__${name}__`));
  const listed = sessions.filter(({ session }) => LISTED_EXTENSIONS[session.agent].includes(key));
  const uses = listed.flatMap((built) =>
    built.steps.filter(isUse).map((step) => ({ built, step }))
  );
  const models = count(
    uses.map(({ built }) => ({ value: `${built.session.agent}|${built.session.models[0]}` }))
  );
  return {
    kind: isSkill ? 'skill' : 'mcp_server',
    name,
    listed_sessions: listed.length,
    used_sessions: new Set(uses.map(({ built }) => built)).size,
    uses: uses.length,
    ...(uses.length > 0
      ? {
          last_used_at: uses
            .map(({ step }) => step.started_at)
            .sort()
            .at(-1),
        }
      : {}),
    used_by: models.map(({ value, count: total }) => {
      const [agent, model] = value.split('|');
      return { agent: agent as CodingAgentId, model, uses: total };
    }),
    ...(isSkill
      ? {}
      : { tools: count(uses.map(({ step }) => ({ value: step.name.split('__').at(-1)! }))) }),
  };
}
