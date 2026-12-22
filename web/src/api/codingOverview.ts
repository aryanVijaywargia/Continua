/**
 * The filters and the answers that Home, Suggestions and the menu read. They are written here
 * until the contract has them; then these types come from it.
 */

import type { components } from '@continua/contracts/generated/typescript/api';

type Schemas = components['schemas'];
type AgentId = Schemas['CodingAgentId'];

/** What the person looks at: some projects and agents, in a time. Without a list, all of them. */
export interface CodingFilter {
  project?: string[];
  agent?: AgentId[];
  machine?: string[];
  /** The first moment, and the moment after the last one. */
  from?: string;
  to?: string;
}

/** From public list prices. `partial` when some of it has no known price. */
export interface CodingCost {
  usd: number;
  partial: boolean;
  /** The date of the prices. */
  prices_from: string;
}

export interface CodingTotals {
  sessions: number;
  with_problems: number;
  active_ms: number;
  /** All kinds of tokens together. */
  tokens: number;
  /** Null or absent when nothing here has a known price. */
  estimated_cost?: CodingCost | null;
}

export interface CodingAgentTotals extends CodingTotals {
  agent: AgentId;
}

export interface CodingProjectTotals extends CodingTotals {
  id: string;
  name: string;
}

export interface CodingModelTotals {
  model: string;
  sessions: number;
  tokens: number;
  estimated_cost?: CodingCost | null;
  /** The first session of this model that Continua knows, of any time. */
  first_seen_at: string;
}

export interface CodingDayTotals extends CodingTotals {
  /** As in 2026-12-22, in the time zone of the server. */
  day: string;
}

export interface CodingWeekTotals {
  from: string;
  to: string;
  sessions: number;
  with_problems: number;
}

export interface CodingProblemGroup {
  kind: Schemas['CodingFactKind'];
  sessions: number;
  times: number;
}

export interface CodingOverview {
  done: {
    sessions: number;
    active_ms: number;
    by_agent: CodingAgentTotals[];
    by_project: CodingProjectTotals[];
    by_model: CodingModelTotals[];
    by_day: CodingDayTotals[];
  };
  wrong: { sessions: number; kinds: CodingProblemGroup[] };
  spent: {
    tokens: number;
    estimated_cost?: CodingCost | null;
    sessions_without_tokens: number;
  };
  /** The time of the same length before. Absent when Continua knows no session of it. */
  previous?: CodingTotals;
  /** The last four weeks, the oldest first, whatever time was asked for. */
  weeks: CodingWeekTotals[];
  claims: CodingClaim[];
  claim_total: number;
  /** What the numbers leave out, one sentence each. */
  not_covered: string[];
  read_up_to?: string;
}

/** One thing that Continua saw, with the numbers and the steps that show it. */
export interface CodingClaim {
  id: string;
  kind: string;
  says: string;
  /** `project` is about one project, `setup` about everything that the person's agents share. */
  scope: 'project' | 'setup';
  repository?: Schemas['CodingRepository'];
  seen: { times: number; sessions: number; of_sessions?: number };
  last_seen_at?: string;
  still_true: 'yes' | 'no' | 'unknown';
  proof: Schemas['CodingStepRef'][];
  next?: string;
  change?: string;
  /** The file that the change goes into. */
  where?: string;
  finding_id?: string;
}

export interface CodingClaimList {
  claims: CodingClaim[];
  total: number;
}
