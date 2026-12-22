/**
 * What the person looks at in the coding agents section: projects, agent, time, and whether the
 * details show. It goes with them from page to page, so it is not in the links. A filter of one
 * page, such as a search, is in the URL of that page.
 */

import { createContext, useCallback, useContext, useMemo, useState } from 'react';
import type { Location } from 'react-router-dom';
import type { CodingAgentId, CodingFilter } from '../../api/coding';
import { AGENT_NAMES } from './words';

export const PERIODS = [
  { id: 'today', label: 'Today', title: 'today', days: 1 },
  { id: '7d', label: '7 days', title: 'last 7 days', days: 7 },
  { id: '30d', label: '30 days', title: 'last 30 days', days: 30 },
  { id: 'all', label: 'All', title: 'all time', days: undefined },
] as const;
export type Period = (typeof PERIODS)[number]['id'];

interface Scope {
  /** Empty for all projects. */
  projects: readonly string[];
  agent?: CodingAgentId;
  period: Period;
}

export interface CodingView extends Scope {
  /** The filters as the server takes them. */
  query: CodingFilter;
  setProjects: (projects: readonly string[]) => void;
  setAgent: (agent: CodingAgentId | undefined) => void;
  setPeriod: (period: Period) => void;
  advanced: boolean;
  setAdvanced: (on: boolean) => void;
}

const SCOPE_KEY = 'continua_coding_scope';
const ADVANCED_KEY = 'continua_coding_advanced';
const ALL: Scope = { projects: [], period: '7d' };

const isPeriod = (value: unknown): value is Period => PERIODS.some(({ id }) => id === value);
const isAgent = (value: unknown): value is CodingAgentId =>
  typeof value === 'string' && Object.hasOwn(AGENT_NAMES, value);

/**
 * The scope lasts as long as the browser tab, so no filter surprises the next day. Another
 * version of Continua can have written it, so each part is checked.
 */
function readScope(): Scope {
  try {
    const kept: unknown = JSON.parse(sessionStorage.getItem(SCOPE_KEY) ?? '{}');
    const { agent, period, projects } = { ...(kept as Partial<Record<keyof Scope, unknown>>) };
    return {
      projects: Array.isArray(projects)
        ? projects.filter((project) => typeof project === 'string')
        : ALL.projects,
      period: isPeriod(period) ? period : ALL.period,
      ...(isAgent(agent) ? { agent } : {}),
    };
  } catch {
    return ALL;
  }
}

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

export function keep(write: () => void) {
  try {
    write();
  } catch {
    // A browser without storage starts with the simple view of everything each time.
  }
}

/** The start of the first day of a period, in the time zone of the browser. */
export function periodStart(period: Period, now = new Date()): string | undefined {
  const days = PERIODS.find(({ id }) => id === period)?.days;
  if (!days) return undefined;
  return new Date(now.getFullYear(), now.getMonth(), now.getDate() - days + 1).toISOString();
}

export const CodingViewContext = createContext<CodingView | null>(null);

/** The last page that was no session, for the way back from one. */
export const CameFromContext = createContext<Location | undefined>(undefined);

export const useCameFrom = () => useContext(CameFromContext);

export function useCodingView(): CodingView {
  const view = useContext(CodingViewContext);
  if (!view) throw new Error('This page is outside of the coding agents section.');
  return view;
}

/** The state behind the section, for its frame. */
export function useCodingViewState(): CodingView {
  const [scope, setScope] = useState(readScope);
  const [advanced, setAdvancedState] = useState(() => read(ADVANCED_KEY) === '1');
  const change = useCallback((part: Partial<Scope>) => {
    setScope((current) => {
      const next = { ...current, ...part };
      keep(() => sessionStorage.setItem(SCOPE_KEY, JSON.stringify(next)));
      return next;
    });
  }, []);
  const setAdvanced = useCallback((on: boolean) => {
    setAdvancedState(on);
    keep(() => localStorage.setItem(ADVANCED_KEY, on ? '1' : '0'));
  }, []);
  // The same text until midnight, so the queries do not start again with each render.
  const from = periodStart(scope.period);

  return useMemo(
    () => ({
      ...scope,
      query: {
        ...(scope.projects.length > 0 ? { project: [...scope.projects] } : {}),
        ...(scope.agent ? { agent: [scope.agent] } : {}),
        ...(from ? { from } : {}),
      },
      setProjects: (projects) => change({ projects }),
      setAgent: (agent) => change({ agent }),
      setPeriod: (period) => change({ period }),
      advanced,
      setAdvanced,
    }),
    [advanced, change, from, scope, setAdvanced]
  );
}

/** The filters without the period. */
export function useAllTime(): CodingFilter {
  const { agent, project } = useCodingView().query;
  return useMemo(
    () => ({ ...(project ? { project } : {}), ...(agent ? { agent } : {}) }),
    [agent, project]
  );
}

export const periodTitle = (period: Period) => PERIODS.find(({ id }) => id === period)!.title;
