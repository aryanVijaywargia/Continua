/**
 * The coding agents API on made-up data. It keeps the consent, the settings and the decisions
 * in memory, so every page of the section works by click before the server has the data.
 */

import type {
  CodingActivityQuery,
  CodingAgentHealth,
  CodingAgentId,
  CodingApi,
  CodingClaimsQuery,
  CodingDecisionRequest,
  CodingDraft,
  CodingDraftKind,
  CodingExtension,
  CodingFailingCommand,
  CodingTool,
  CodingFacetValue,
  CodingFactKind,
  CodingFilter,
  CodingFinding,
  CodingHelper,
  CodingRepairChange,
  CodingRepairRequest,
  CodingFindingDetail,
  CodingMatch,
  CodingMissedList,
  CodingProjectList,
  CodingReview,
  CodingReviewRequest,
  CodingSameProject,
  CodingSession,
  CodingSessionsQuery,
  CodingSessionSort,
  CodingSetupItem,
  CodingSetupRequest,
  CodingSharedChange,
  CodingSharedChoices,
  CodingSkillAdvice,
  CodingSkillList,
  CodingChangeTest,
  CodingSkillTestList,
  CodingSkillUse,
  CodingSkillUseList,
  CodingStatus,
  CodingStep,
  CodingText,
} from '../../../api/coding';
import { ApiError } from '../../../api/client';
import {
  APPLIED_CHANGES,
  COPY,
  LISTED_EXTENSIONS,
  PARENTS,
  REPOSITORIES,
  SESSION_PLANS,
} from './plans';
import { findInInput, findPlace } from '../session/findPlace';
import { problemOf } from '../words';
import { countHours, drawActivity } from './activity';
import { writeDraft } from './drafts';
import { SampleSetup } from './cleanUp';
import { SampleRepairs } from './repairs';
import { SampleSharedSetups } from './sharedSetup';
import { sampleEffects } from './effects';
import { fullClaims, fullExtensions, fullSkills } from './fullSetup';
import { moreServers, moreSkills, SERVER_ORIGINS } from './moreSkills';
import { CLAIM_PREFIX, extensionOf, isUseOf, listClaims, writeOverview } from './overview';
import { fileIn, findFindings, findingId, isAfter, type Found } from './findings';
import { seenIn, usesInSessions, usesOfMade, withPlaces } from './skillPlaces';
import { sampleMissed, sampleSkills } from './skills';
import { factsOfTests, sampleSkillTests } from './skillTests';
import { AGENTS, buildSession, stepRef, type BuiltSession } from './sessionBuilder';

const HOUR = 3_600_000;
/** The largest page that the contract allows. */
const MAX_LIMIT = 200;

const SORT_VALUES: Record<CodingSessionSort, (session: CodingSession) => number> = {
  last_activity: (session) => Date.parse(session.last_activity_at),
  length: (session) => session.length_ms,
  output_tokens: (session) => session.tokens.output,
  longest_wait: (session) => session.longest_wait_ms ?? 0,
  estimated_cost: (session) => session.estimated_cost?.usd ?? 0,
};

const FACT_KINDS: readonly CodingFactKind[] = [
  'ended_failing',
  'failed_again',
  'said_passed',
  'unmarked_failures',
  'long_wait',
  'blocked_calls',
  'subagent_output',
  'compacted',
];

/** These findings are made of commands, which are private text. */
const NEEDS_TEXT: ReadonlyArray<CodingFinding['kind']> = [
  'worked_instead',
  'repeated',
  'not_seen_again',
];

/** Starts the id of a line in an instruction file, before the id of its claim. */
const ADVICE_CHANGE = 'advice-';

const FAULTS: ReadonlyArray<CodingSkillAdvice['facts'][number]['kind']> = [
  'gone',
  'command_fails',
  'no_description',
];
const JUST_REPAIRED = {
  kind: 'too_early',
  says: 'It was repaired just now, so no session had it as it is.',
} as const;

export interface SampleApiOptions {
  now?: number;
  /** The first visit, before the person lets Continua read the sessions. */
  firstVisit?: boolean;
  /** The person allowed only these projects, in a check-up, and no agent as a whole. */
  onlyProjects?: readonly string[];
  /** One of the projects has an older copy in another folder. */
  withCopy?: boolean;
  /** As on a computer with more than forty skills. */
  manySkills?: boolean;
  /** With `manySkills`: as many faults and problems as a setup has after a year. */
  fullSetup?: boolean;
  /** In some projects, two agents follow different rules. */
  twoSetups?: boolean;
  /** Whether the agent of the person can repair skills here. Without it, there is none. */
  helper?: CodingHelper['state'];
  /** How long a repair takes. */
  repairMs?: number;
  /** How long each answer of the import takes. */
  importTickMs?: number;
}

export function createSampleApi(options: SampleApiOptions = {}): CodingApi {
  return new SampleApi(options);
}

class SampleApi implements CodingApi {
  private readonly now: number;
  private readonly importTickMs: number;
  private readonly withCopy: boolean;
  private readonly manySkills: boolean;
  private readonly fullSetup: boolean;
  /** Built at the first question, so a page that needs only the status stays quick. */
  private sessions?: BuiltSession[];
  private status: CodingStatus;
  private importStartedAt = 0;
  /** The projects whose sessions stay stored after the person took the permission back. */
  private allowedBefore: string[] = [];
  /** The projects that the person said are another one, and that one. */
  private readonly joined = new Map<string, string>();
  private readonly decisions = new Map<string, CodingFinding['decision']>();
  private readonly reviews = new Map<string, CodingReview>();
  private readonly setup = new SampleSetup();
  private readonly repairs: SampleRepairs;
  private readonly shared: SampleSharedSetups;

  constructor({
    now = Date.now(),
    firstVisit = false,
    onlyProjects,
    importTickMs = 90,
    withCopy = false,
    manySkills = false,
    fullSetup = false,
    twoSetups = false,
    helper,
    repairMs = 6000,
  }: SampleApiOptions) {
    this.repairs = new SampleRepairs(helper, repairMs);
    this.shared = new SampleSharedSetups(now, twoSetups, (id) => this.repairs.hasCompared(id));
    this.now = now;
    this.importTickMs = importTickMs;
    this.withCopy = withCopy;
    this.manySkills = manySkills;
    this.fullSetup = fullSetup;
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
    if (onlyProjects) {
      this.status.projects = Object.values(REPOSITORIES)
        .filter(({ name }) => onlyProjects.includes(name))
        .map(({ id, name, path }) => ({ id, name, path }));
      this.finishImport([]);
    } else if (!firstVisit) {
      this.finishImport(['claude_code', 'codex', 'gemini_cli']);
    }
  }

  private get built(): BuiltSession[] {
    this.sessions ??= buildAll(this.now).map((built) =>
      this.withCopy ? inCopy(built, this.now) : built
    );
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
      projects: undefined,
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

  async takeBackPermission(project: string): Promise<CodingStatus> {
    const projects = this.status.projects ?? [];
    const left = projects.filter(({ id }) => id !== project);
    if (left.length === projects.length) {
      throw new ApiError(404, 'not_found', 'There is no such project.');
    }
    this.allowedBefore = [...this.allowedBefore, project];
    this.status = {
      ...this.status,
      projects: left.length > 0 ? left : undefined,
    };
    return structuredClone(this.status);
  }

  async listProjects(): Promise<CodingProjectList> {
    this.requireConsent();
    const projects = new Map<string, CodingProjectList['projects'][number]>();
    for (const built of this.readable()) {
      const own = this.shown(built.session).repository;
      const session = this.shown(this.inProject(built).session);
      const { repository } = session;
      const known = projects.get(repository.id);
      const project = known ?? {
        repository,
        sessions: 0,
        last_activity_at: session.last_activity_at,
        joined: [],
      };
      project.sessions += 1;
      if (session.last_activity_at > project.last_activity_at) {
        project.last_activity_at = session.last_activity_at;
      }
      if (own.id !== repository.id && !project.joined.some(({ id }) => id === own.id)) {
        project.joined.push(own);
      }
      projects.set(repository.id, project);
    }
    return {
      projects: [...projects.values()].sort((a, b) =>
        b.last_activity_at.localeCompare(a.last_activity_at)
      ),
    };
  }

  async answerProject(
    project: string,
    { other, same }: CodingSameProject
  ): Promise<CodingProjectList> {
    const { projects } = await this.listProjects();
    if (project === other) throw new ApiError(400, 'invalid_request', 'other is another project.');
    for (const id of [project, other]) {
      if (!projects.some(({ repository }) => repository.id === id)) throw notFound();
    }
    if (same) {
      for (const { finding } of this.found()) {
        const { decision, repository } = finding;
        if (repository.id !== project || decision.state === 'open') continue;
        // The server keeps what the person said about it, under the id that it has from now on.
        this.decisions.set(finding.id.replace(project, other), decision);
      }
      this.joined.set(project, other);
    }
    return this.listProjects();
  }

  async separateProject(project: string): Promise<CodingProjectList> {
    this.requireConsent();
    if (!this.joined.delete(project)) throw notFound();
    return this.listProjects();
  }

  async updateSettings(body: Parameters<CodingApi['updateSettings']>[0]): Promise<CodingStatus> {
    this.status = {
      ...this.status,
      settings: { ...this.status.settings, ...body },
    };
    return structuredClone(this.status);
  }

  async deleteData(): Promise<void> {
    const { agents } = this.status;
    this.decisions.clear();
    this.reviews.clear();
    this.joined.clear();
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
    const all = this.usersOf(query).map((built): CodingSession => {
      const places = query.q ? this.places(built, query.q) : [];
      if (places.length === 0) return this.shown(built.session);
      const best =
        places.find((match) => match.in === 'prompt') ??
        places.find((match) => match.in === 'answer') ??
        places[0];
      return {
        ...this.shown(built.session),
        found: { total: places.length, best },
      };
    });
    const matching = (left?: keyof CodingSessionsQuery) =>
      all.filter((session) => matches(session, left ? { ...query, [left]: undefined } : query));
    const ofAnyFact = all.filter((session) =>
      matches(session, { ...query, fact: undefined, problem: undefined })
    );
    const value = SORT_VALUES[query.sort ?? 'last_activity'];
    const sessions = matching().sort((a, b) => value(b) - value(a));
    const offset = query.offset ?? 0;
    return {
      sessions: sessions.slice(offset, offset + (query.limit ?? 50)),
      total: sessions.length,
      facets: {
        agents: count(matching('agent').map((session) => ({ value: session.agent }))),
        repositories: count(
          matching('project').map(({ repository }) => ({
            value: repository.id,
            label: repository.name,
          }))
        ),
        machines: count(
          matching('machine').map(({ machine }) => ({
            value: machine.id,
            label: machine.name,
          }))
        ),
        facts: FACT_KINDS.flatMap((kind): CodingFacetValue[] => {
          const total = ofAnyFact.filter((session) => hasFact(session, kind)).length;
          return total > 0 ? [{ value: kind, count: total }] : [];
        }),
        problems: ofAnyFact.filter((session) => problemOf(session) !== undefined).length,
      },
    };
  }

  /** The sessions that used a skill or a server, or all of them. */
  private usersOf(query: CodingSessionsQuery) {
    const { extension: name, extension_kind: kind } = query;
    const sessions = this.visible();
    if (!name || !kind) return sessions;
    const users = sessions.filter(({ steps }) =>
      steps.some((step) => !step.inherited && isUseOf({ kind, name }, step))
    );
    // The skills and servers of `moreSkills` are in no session.
    if (!this.manySkills || users.length > 0) return users;
    const added = [...moreSkills(query.from), ...moreServers(query.from)];
    const count = added.find((one) => one.kind === kind && one.name === name)?.used_sessions;
    return sessions
      .filter(({ session }) => matches(session, query))
      .sort((a, b) => b.session.last_activity_at.localeCompare(a.session.last_activity_at))
      .slice(0, count);
  }

  async listLatestSessions({ per_project = 3, ...query }: CodingFilter & { per_project?: number }) {
    const { facets, sessions } = await this.listSessions({
      ...query,
      limit: MAX_LIMIT,
    });
    const ids = [...new Set(sessions.map(({ repository }) => repository.id))];
    return {
      projects: ids.map((id) => {
        const own = sessions.filter(({ repository }) => repository.id === id);
        return {
          repository: own[0].repository,
          total: facets.repositories.find(({ value }) => value === id)?.count ?? own.length,
          sessions: own.slice(0, per_project),
        };
      }),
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

  async listMatches(sessionId: string, { limit = 100, q }: { q: string; limit?: number }) {
    const places = this.places(this.find(sessionId), q);
    return { matches: places.slice(0, limit), total: places.length };
  }

  /** The texts of a session that contain this one. */
  private places(built: BuiltSession, q: string): CodingMatch[] {
    if (this.status.settings.hide_text) return [];
    const { prompts, requests, steps, texts } = built;
    const inLine = (text: string) => text.replace(/\s+/g, ' ');
    const place = (text = '', isInput = false) => {
      const match = isInput ? findInInput(text, q) : findPlace(text, q);
      if (!match) return [];
      const end = match.index + match[0].length;
      const start = Math.max(0, match.index - 60);
      const read = (part: string) =>
        inLine(
          isInput && text.startsWith('{')
            ? part.replace(/\\n/g, ' ').replace(/\\(["\\])/g, '$1')
            : part
        );
      return [
        {
          before:
            (start > 0 ? '…' : '') +
            read(text.slice(start, match.index)).replace('{"command":"', ''),
          text: read(match[0]),
          after: read(text.slice(end, end + 160)) + (end + 160 < text.length ? '…' : ''),
        },
      ];
    };
    const found = [
      ...requests
        .filter((request) => !request.inherited)
        .flatMap(({ id, number, started_at }) =>
          place(prompts.get(id)).map((match) => ({
            at: started_at,
            match: { in: 'prompt' as const, request_number: number, ...match },
          }))
        ),
      ...steps
        .filter((step) => !step.inherited)
        .flatMap((step) => {
          const { input, output } = texts.get(step.id) ?? {};
          const of = { name: step.name, step: stepRef(step) };
          return [
            ...place(input?.text, true).map((match) => ({
              in: 'input' as const,
              ...of,
              ...match,
            })),
            ...place(output?.text).map((match) => ({
              in: step.kind === 'LLM' ? ('answer' as const) : ('output' as const),
              ...of,
              ...match,
            })),
          ].map((match) => ({ at: step.started_at, match }));
        }),
    ];
    return found.sort((a, b) => a.at.localeCompare(b.at)).map(({ match }) => match);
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
    return {
      input: this.shownText(text.input),
      output: this.shownText(text.output),
    };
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

  async getOverview(query: CodingFilter) {
    this.requireConsent();
    return writeOverview({
      sessions: this.visible().map(({ session }) => this.shown(session)),
      matches,
      query,
      now: this.now,
    });
  }

  async getActivity(query: CodingActivityQuery) {
    return drawActivity(this.matching(query), query, this.now);
  }

  async getHours(query: CodingFilter & { time_zone: string }) {
    return countHours(this.matching(query), query.time_zone);
  }

  private matching(query: CodingFilter): CodingSession[] {
    this.requireConsent();
    return this.visible().flatMap(({ session }) => (matches(session, query) ? [session] : []));
  }

  async listClaims(query: CodingClaimsQuery) {
    const { findings } = await this.listFindings(query);
    const sessions = this.visible().filter(({ session }) => matches(session, query));
    const list = listClaims(
      sessions,
      findings,
      new Map(this.found().map(({ cases, finding }) => [finding.id, cases])),
      (claim) => this.decisions.get(claim.id.replace(CLAIM_PREFIX, '')),
      query
    );
    if (this.fullSetup && !query.decided) {
      const isDecided = ({ id }: { id: string }) =>
        (this.decisions.get(id.replace(CLAIM_PREFIX, ''))?.state ?? 'open') !== 'open';
      list.claims.push(...fullClaims(sessions).filter((claim) => !isDecided(claim)));
      list.total = list.claims.length;
    }
    list.claims = list.claims.map((claim) => {
      const change = this.repairs.lineFor(claim.id);
      const made = change
        ? { ...claim, change, where: 'CLAUDE.md', can_add: true, can_write: false }
        : claim;
      return made.can_add && made.where
        ? { ...made, file: fileIn(made.repository ?? {}, made.where) }
        : made;
    });
    return list;
  }

  async listFindings(query: CodingFilter) {
    this.requireConsent();
    const findings = this.found()
      .filter(({ cases }) => cases.some(({ built }) => matches(built.session, query)))
      .map(({ finding }) => finding)
      .sort(
        (a, b) =>
          Number(b.decision.state === 'open') - Number(a.decision.state === 'open') ||
          b.last_seen_at.localeCompare(a.last_seen_at)
      );
    return { findings, outdated: false };
  }

  async getFinding(
    id: string,
    { limit = 50 }: { limit?: number } = {}
  ): Promise<CodingFindingDetail> {
    const { cases, finding } = this.findingWith(id);
    const { decision } = finding;
    const hide = this.status.settings.hide_text;
    const rows = [...cases]
      .sort((a, b) => b.step.started_at.localeCompare(a.step.started_at))
      .slice(0, limit)
      .map(({ built, evidence, step }) => ({
        step: stepRef(step),
        at: step.started_at,
        after_change: isAfter(step, decision),
        ...(step.check ? { feeds_pipe: step.check.feeds_pipe } : {}),
        ...(hide
          ? {}
          : {
              session_title: built.session.title,
              command: step.title,
              evidence,
            }),
      }));
    return { finding, cases: rows, case_total: cases.length };
  }

  async decide({ ids, reason: text, skill, state }: CodingDecisionRequest) {
    const reason = text?.trim();
    if (state === 'rejected' && !reason) {
      throw new ApiError(400, 'invalid_request', 'This needs a reason.');
    }
    const decided_at = new Date().toISOString();
    for (const id of ids) {
      this.decisions.set(
        id.replace(CLAIM_PREFIX, ''),
        state === 'open'
          ? { state }
          : {
              state,
              decided_at,
              ...(reason ? { reason } : {}),
              ...(skill ? { skill } : {}),
            }
      );
    }
  }

  async reviewFinding(id: string, body: CodingReviewRequest): Promise<CodingFinding> {
    this.findingWith(id);
    const reason = body.reason?.trim();
    if (body.verdict === 'wrong' && !reason) {
      throw new ApiError(400, 'invalid_request', 'A wrong finding needs a reason.');
    }
    if (body.verdict === 'none') this.reviews.delete(id);
    else
      this.reviews.set(id, {
        verdict: body.verdict,
        ...(reason ? { reason } : {}),
      });
    return this.findingWith(id).finding;
  }

  async getDraft(id: string, kind: CodingDraftKind): Promise<CodingDraft> {
    const found = this.findingWith(id);
    if (!found.finding.drafts.includes(kind)) throw notFound();
    if (found.finding.drafts_off) {
      throw new ApiError(409, 'coding_text_missing', 'Continua has no text of these sessions.');
    }
    return writeDraft(found, kind);
  }

  async listEffects({ agent, from, project }: CodingFilter) {
    this.requireConsent();
    return {
      outdated: false,
      changes: sampleEffects(
        (effect) =>
          (!agent || agent.includes(effect.agent)) &&
          (!project || !effect.repository || project.includes(effect.repository.id)) &&
          (!from || effect.at >= from)
      ),
    };
  }

  async getChangeTest(change: string): Promise<CodingChangeTest> {
    this.requireConsent();
    const { at, no_test } = this.advice.get(change) ?? {};
    if (!at) throw new Error('There is no such change.');
    if (no_test) return { why_not: no_test, requests: [], shows_problem: false };
    const day = 86_400_000;
    return {
      command: 'continua changes test change_12',
      usual_runs: 8,
      most_runs: 24,
      shows_problem: true,
      requests: [
        ...this.visible()
          .slice(0, 2)
          .map(({ session }) => ({ session_id: session.id })),
        { commit: '4be1c07d', title: 'Round the total of an order to two digits' },
        { commit: '91f2a3bc', title: 'Show the tax below the price' },
      ].map((task, index) => ({
        ...task,
        at: new Date(Date.parse(at) - (index + 1) * day).toISOString(),
      })),
    };
  }

  async getCleanUp({ agent, project }: CodingFilter) {
    this.requireConsent();
    const list = this.setup.list(
      (item) =>
        (!agent || agent.includes(item.agent)) &&
        (!project || !item.repository || project.includes(item.repository.id))
    );
    const { projects } = await this.listProjects();
    const named = (item: CodingSetupItem): CodingSetupItem => {
      const known = projects.find(({ repository }) => repository.id === item.repository?.id);
      return known ? { ...item, repository: known.repository } : item;
    };
    return {
      ...list,
      items: list.items.map(named),
      done: [...this.advice.values(), ...this.shared.done(), ...list.done.map(named)],
    };
  }

  /** What Continua wrote into instruction files, by the id of the change. */
  private readonly advice = new Map<string, CodingSetupItem>();

  async changeSetup(body: CodingSetupRequest) {
    if (body.action === 'add_advice') {
      const [first] = body.ids;
      const [{ claims }, { findings }] = await Promise.all([
        this.listClaims({}),
        this.listFindings({}),
      ]);
      const claim = claims.find(({ id }) => id === first);
      const change = findings.find(({ id }) => id === first)?.change;
      const change_id = ADVICE_CHANGE + first;
      this.advice.set(change_id, {
        id: change_id,
        kind: 'advice',
        agent: claim?.agent ?? 'claude_code',
        repository: claim?.repository,
        name: claim?.change ?? change?.text ?? '',
        says: `Continua added it to \`${claim?.file ?? change?.file ?? '~/.claude/CLAUDE.md'}\`.`,
        answers: body.ids.map((id) => id.replace(/^claim_/, '')),
        ...(claim && claim.agent !== 'claude_code'
          ? {
              no_test:
                'This line is for Codex, and Continua can run only Claude Code in a test so far.',
            }
          : {}),
        state: 'off',
        at: new Date().toISOString(),
      });
      await this.decide({ ids: body.ids, state: 'applied' });
      return { results: body.ids.map((id) => ({ id, done: true, change: change_id })) };
    }
    const [id] = body.ids;
    if (this.shared.bringBack(id)) return { results: [{ id, done: true }] };
    const advice = this.advice.get(id);
    if (advice) {
      this.advice.delete(id);
      await this.decide({ ids: advice.answers ?? [], state: 'open' });
      return { results: [{ id, done: true }] };
    }
    const { claims, results } = this.setup.change(body);
    if (claims.length > 0) {
      await this.decide({
        ids: claims,
        state: body.action === 'bring_back' ? 'open' : 'applied',
      });
    }
    return { results };
  }

  async listSharedSetups() {
    this.requireConsent();
    return this.shared.list();
  }

  async getSharedSetup(project: string) {
    return this.shared.get(project);
  }

  async planSharedSetup(project: string, choices: CodingSharedChoices) {
    return this.shared.plan(project, choices);
  }

  async changeSharedSetup(project: string, body: CodingSharedChange) {
    return this.shared.change(project, body);
  }

  async listHelpers() {
    return this.repairs.helpers();
  }

  async setHelperKey(_agent: CodingAgentId, key: string) {
    return this.repairs.setKey(key);
  }

  async listRepairs() {
    this.requireConsent();
    return { repairs: this.repairs.list() };
  }

  async getRepair(id: string) {
    return this.repairs.get(id);
  }

  async listRepairFiles(names: readonly string[]) {
    const { skills } = await this.listSkills({});
    return this.repairs.files(skills.filter(({ name }) => names.includes(name)));
  }

  async startRepair(body: CodingRepairRequest) {
    const { skills } = await this.listSkills({});
    return this.repairs.start(
      body,
      skills.filter(({ name }) => body.skills?.includes(name))
    );
  }

  async changeRepair(id: string, body: CodingRepairChange) {
    const repair = this.repairs.change(id, body);
    if (repair.kind === 'new_skill' && repair.claim && ['save', 'undo'].includes(body.action)) {
      await this.decide({
        ids: [repair.claim],
        ...(body.action === 'save'
          ? { state: 'applied', skill: repair.skills[0] }
          : { state: 'open' }),
      });
    }
    return repair;
  }

  async listExtensions(query: CodingFilter) {
    return this.extensionsOf(query);
  }

  /** The skills that are in no made-up session. */
  private madeSkills(from?: string): CodingExtension[] {
    return [
      ...(this.manySkills ? moreSkills(from) : []),
      ...(this.fullSetup ? fullExtensions() : []),
    ];
  }

  async listSkillUses(query: CodingFilter): Promise<CodingSkillUseList> {
    this.requireConsent();
    const sessions = this.visible().filter(({ session }) => matches(session, query));
    const off = this.setup.skillsOff();
    const names = Object.values(LISTED_EXTENSIONS)
      .flat()
      .filter((key) => key.startsWith('Skill:'))
      .map((key) => key.slice('Skill:'.length));
    return {
      session_count: sessions.length,
      skills: [
        ...[...new Set(names)].flatMap((name) =>
          usesInSessions(
            name,
            sessions.filter(({ session }) =>
              LISTED_EXTENSIONS[session.agent].includes(`Skill:${name}`)
            ),
            query.from
          )
        ),
        ...this.madeSkills().flatMap((skill) => usesOfMade(skill, query)),
      ].filter(({ name, sessions }) => sessions > 0 && !off.has(name)),
    };
  }

  /** Apart, so that a test can count what a page asks for. */
  private extensionsOf(query: CodingFilter) {
    this.requireConsent();
    const sessions = this.visible().filter(({ session }) => matches(session, query));
    const keys = [...new Set(sessions.flatMap(({ session }) => LISTED_EXTENSIONS[session.agent]))];
    const extensions = keys
      .map((key) => extensionRow(key, sessions))
      .sort((a, b) => b.uses - a.uses || a.name.localeCompare(b.name));
    if (this.manySkills) {
      extensions.push(...moreServers(query.from).flatMap((server) => onlyIn(server, query)));
    }
    extensions.push(...this.madeSkills(query.from).flatMap((skill) => onlyIn(skill, query)));
    extensions.sort((a, b) => b.uses - a.uses || a.name.localeCompare(b.name));
    for (const one of extensions) {
      if (one.kind !== 'mcp_server') continue;
      one.origin = SERVER_ORIGINS[one.name];
      // The same as its claim says.
      if (this.fullSetup && one.name === 'tracker') one.failed = one.uses;
    }
    return { extensions, session_count: sessions.length };
  }

  async listSkills({ agent, project }: CodingFilter): Promise<CodingSkillList> {
    const { extensions } = this.extensionsOf({ agent, project });
    const made = new Map(this.madeSkills().map((skill) => [skill.name, skill]));
    const setup = await this.getCleanUp({ agent, project });
    const sessions = this.visible().filter(({ session }) => matches(session, { agent, project }));
    const own = this.fullSetup ? fullSkills() : [];
    const names = new Set(own.map(({ name }) => name));
    const list = sampleSkills(
      extensions.filter(({ name }) => !names.has(name)),
      setup,
      sessions
    );
    list.skills.unshift(...own);
    const { tests } = await this.listSkillTests();
    const off = this.setup.skillsOff();
    const repaired = this.repairs.repaired();
    const there = list.skills
      .filter(({ name }) => !off.has(name))
      .map((skill): CodingSkillAdvice => {
        if (!repaired.has(skill.name) || skill.group !== 'fix') return skill;
        const facts = skill.facts.filter(({ kind }) => !FAULTS.includes(kind));
        return facts.length > 0
          ? { ...skill, facts, group: facts[0].kind === 'not_tested' ? 'worth_a_test' : 'fine' }
          : { ...skill, facts: [{ ...skill.facts[0], ...JUST_REPAIRED }], group: 'fine' };
      });
    return {
      ...list,
      skills: there
        .map(withPlaces)
        .map((skill) =>
          skill.files.length > 0 ? { ...skill, off_files: ['~/.claude/settings.json'] } : skill
        )
        .flatMap((skill) => {
          const own = made.get(skill.name);
          if (!own) return [skill];
          const uses = usesOfMade(own, { agent, project });
          return uses.length > 0 ? [{ ...skill, seen: seenIn(skill, uses) }] : [];
        })
        .map((skill) => {
          const own = tests.filter((test) => test.skill === skill.name).map(({ name }) => name);
          const tested = factsOfTests(tests, skill.name);
          if (tested.length === 0) return { ...skill, tests: own };
          const facts = [...tested, ...skill.facts.filter(({ kind }) => kind !== 'not_tested')];
          return {
            ...skill,
            facts,
            tests: own,
            group: tested[0].do ? 'try_without' : 'fine',
          };
        }),
    };
  }

  async listSkillTests(): Promise<CodingSkillTestList> {
    this.requireConsent();
    return { tests: this.manySkills ? sampleSkillTests() : [] };
  }

  async listMissed(skill: string, { agent, project }: CodingFilter): Promise<CodingMissedList> {
    this.requireConsent();
    const sessions = this.visible().filter(({ session }) => matches(session, { agent, project }));
    return sampleMissed(skill, sessions);
  }

  async listTools(query: CodingFilter) {
    this.requireConsent();
    const steps = this.visible().flatMap(({ session, steps: own }) =>
      matches(session, query)
        ? own
            .filter(({ inherited, kind }) => kind === 'TOOL' && !inherited)
            .map((step) => ({ agent: session.agent, step }))
        : []
    );
    return { built_in: builtInTools(steps), commands: failingCommands(steps) };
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
            {
              level: 'record_type',
              name: 'plan_update',
              count: 41,
              first_version: '0.31.0',
            },
            {
              level: 'missing_field',
              name: 'usage.cached',
              count: 6,
              first_version: '0.31.0',
            },
          ]
        : agent === 'claude_code'
          ? [
              {
                level: 'subtype',
                name: 'system/theme_note',
                count: 3,
                first_version: '2.1.340',
              },
            ]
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
    return this.readable().map((built) => this.inProject(built));
  }

  /** The session in the project that the person said it is of. */
  private inProject(built: BuiltSession): BuiltSession {
    const own = built.session.repository;
    let other = this.joined.get(own.id);
    while (other && this.joined.has(other)) other = this.joined.get(other);
    const known =
      this.built.find(({ session }) => session.repository.id === other)?.session.repository ?? own;
    const isOne = [...this.joined.keys()].some((id) => id in PARENTS);
    if (known === own && (!this.withCopy || isOne)) return built;
    const parent = this.withCopy && !isOne ? PARENTS[known.id] : undefined;
    const repository = { ...known, ...(parent ? { parent } : {}) };
    return { ...built, session: { ...built.session, repository } };
  }

  private readable(): BuiltSession[] {
    const agents = this.consented();
    const projects = [...(this.status.projects ?? []).map(({ id }) => id), ...this.allowedBefore];
    return this.built.filter(
      ({ session }) =>
        agents.includes(session.agent) || projects.includes(session.repository?.id ?? '')
    );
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
        sessions: SESSION_PLANS.filter(
          (plan) =>
            agents.includes(plan.agent) ||
            this.status.projects?.some(({ id }) => id === REPOSITORIES[plan.repository].id)
        ).length,
        started_at: this.status.import?.started_at ?? finished,
        finished_at: finished,
      },
    };
  }

  private requireConsent() {
    if (this.status.state === 'consent_needed') {
      throw new ApiError(
        409,
        'coding_consent_needed',
        'Nobody has let Continua read the sessions yet.'
      );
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

  private found(): Found[] {
    const hide = this.status.settings.hide_text;
    const answers = {
      decision: (id: string) => this.decisions.get(id) ?? { state: 'open' as const },
      review: (id: string) => this.reviews.get(id),
    };
    return findFindings(this.visible(), this.now, answers)
      .filter(({ finding }) => !hide || !NEEDS_TEXT.includes(finding.kind))
      .map(({ cases, finding }) => ({
        cases,
        finding: {
          ...finding,
          repository: this.shown(cases[0].built.session).repository,
          ...(hide ? { drafts_off: 'text_hidden' as const } : {}),
        },
      }));
  }

  private findingWith(id: string): Found {
    const found = this.found().find(({ finding }) => finding.id === id);
    if (!found) throw notFound();
    return found;
  }
}

function inCopy(built: BuiltSession, now: number): BuiltSession {
  const { session } = built;
  const isOld = now - Date.parse(session.last_activity_at) >= COPY.hours * HOUR;
  return session.repository.id === COPY.of.id && isOld
    ? { ...built, session: { ...session, repository: COPY.repository } }
    : built;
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

const notFound = () => new ApiError(404, 'not_found', 'Resource not found');

const hasFact = (session: CodingSession, kind: CodingFactKind) =>
  session.facts.some((fact) => fact.kind === kind);

function matches(session: CodingSession, query: CodingSessionsQuery): boolean {
  const text = [session.title, session.repository.name, session.branch, session.id]
    .join('\n')
    .toLowerCase();
  return (
    (!query.agent || query.agent.includes(session.agent)) &&
    (!query.project || query.project.includes(session.repository.id)) &&
    (!query.machine || query.machine.includes(session.machine.id)) &&
    (!query.fact || hasFact(session, query.fact)) &&
    (!query.model || session.models.includes(query.model)) &&
    (!query.problem || problemOf(session) !== undefined) &&
    (!query.from || session.last_activity_at >= query.from) &&
    (!query.to || session.started_at < query.to) &&
    (!query.q || session.found !== undefined || text.includes(query.q.toLowerCase()))
  );
}

function count(values: ReadonlyArray<{ value: string; label?: string }>): CodingFacetValue[] {
  const counts = new Map<string, CodingFacetValue>();
  for (const { value, label } of values) {
    const known = counts.get(value);
    counts.set(value, {
      value,
      ...(label ? { label } : {}),
      count: (known?.count ?? 0) + 1,
    });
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

interface ToolCall {
  agent: CodingAgentId;
  step: CodingStep;
}

function builtInTools(calls: readonly ToolCall[]): CodingTool[] {
  const own = calls.filter(({ step }) => step.name !== 'Skill' && !step.name.startsWith('mcp__'));
  return [...new Set(own.map(({ step }) => step.name))]
    .map((name): CodingTool => {
      const of = own.filter(({ step }) => step.name === name);
      const times = of.flatMap(({ step }) => step.latency_ms ?? []).sort((a, b) => a - b);
      return {
        name,
        agents: [...new Set(of.map(({ agent }) => agent))],
        calls: of.length,
        failed: of.filter(({ step }) => step.mark === 'error').length,
        ...(times.length > 0 ? { median_duration_ms: times[Math.floor(times.length / 2)] } : {}),
      };
    })
    .sort((a, b) => b.calls - a.calls);
}

function failingCommands(calls: readonly ToolCall[]): CodingFailingCommand[] {
  const checks = calls.flatMap(({ step }) => (step.check ? [{ step, check: step.check }] : []));
  return [...new Set(checks.map(({ check }) => check.tool))]
    .flatMap((name): CodingFailingCommand[] => {
      const runs = checks.filter(({ check }) => check.tool === name);
      const failed = runs
        .filter(({ check }) => check.verdict === 'failed')
        .map(({ step }) => step)
        .sort((a, b) => a.started_at.localeCompare(b.started_at));
      const last = failed.at(-1);
      if (!last) return [];
      return [
        {
          name,
          runs: runs.length,
          failed: failed.length,
          last_failed_at: last.started_at,
          proof: {
            session_id: last.session_id,
            step: stepRef(last),
            at: last.started_at,
          },
        },
      ];
    })
    .sort((a, b) => b.failed - a.failed);
}

/** How often something was used in each quarter of an hour, the first one first. */
function overTime(steps: readonly CodingStep[]) {
  const quarter = 15 * 60_000;
  const uses = new Map<number, number>();
  for (const step of steps) {
    const at = Math.floor(Date.parse(step.started_at) / quarter) * quarter;
    uses.set(at, (uses.get(at) ?? 0) + 1);
  }
  return [...uses]
    .sort(([a], [b]) => a - b)
    .map(([at, count]) => ({ at: new Date(at).toISOString(), uses: count }));
}

/** What the chosen projects and agents used of a skill that is in no made-up session. */
function onlyIn(skill: CodingExtension, { agent, project }: CodingFilter): CodingExtension[] {
  if (!agent && !project) return [skill];
  const uses = usesOfMade(skill, { agent, project });
  if (uses.length === 0) return [];
  const sum = (of: (use: CodingSkillUse) => number) => uses.reduce((all, use) => all + of(use), 0);
  const uses_over_time = uses
    .flatMap((use) => use.uses_over_time)
    .sort((a, b) => a.at.localeCompare(b.at));
  const all = uses_over_time.reduce((all, { uses }) => all + uses, 0);
  return [
    {
      ...skill,
      tools: skill.tools?.map(({ count, value }) => ({
        value,
        count: Math.round((count * all) / Math.max(1, skill.uses)),
      })),
      listed_sessions: sum(({ sessions }) => sessions),
      used_sessions: sum(({ opened_sessions }) => opened_sessions),
      uses: all,
      uses_over_time,
      used_by: uses.flatMap(({ agent, models }) =>
        models.map(({ model, opened_sessions }) => ({ agent, model, uses: opened_sessions }))
      ),
    },
  ];
}

function extensionRow(key: string, sessions: readonly BuiltSession[]): CodingExtension {
  const extension = extensionOf(key);
  const listed = sessions.filter(({ session }) => LISTED_EXTENSIONS[session.agent].includes(key));
  const uses = listed.flatMap((built) =>
    built.steps
      .filter((step) => !step.inherited && isUseOf(extension, step))
      .map((step) => ({ built, step }))
  );
  const models = count(
    uses.map(({ built }) => ({
      value: `${built.session.agent}|${built.session.models[0]}`,
    }))
  );
  return {
    ...extension,
    listed_sessions: listed.length,
    used_sessions: new Set(uses.map(({ built }) => built)).size,
    uses: uses.length,
    failed: uses.filter(({ step }) => step.mark === 'error').length,
    uses_over_time: overTime(uses.map(({ step }) => step)),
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
    ...(extension.kind === 'skill'
      ? {}
      : {
          tools: count(uses.map(({ step }) => ({ value: step.name.split('__').at(-1)! }))),
        }),
  };
}
