/** What the person clicked in the made-up projects. It lasts until the page loads again. */

import { createContext, useContext, useSyncExternalStore } from 'react';
import type { Choices } from './files';
import { SETUP_PROJECTS, type Agent } from './sample';

export interface ProjectState extends Choices {
  isComparing: boolean;
  isSaved: boolean;
  /** The skills that the person leaves out. */
  leftSkills: readonly string[];
  skillPicks: Readonly<Record<string, Agent | 'keep'>>;
  areSkillsSaved: boolean;
}

const START: ProjectState = {
  places: {},
  picks: {},
  isCompared: false,
  dropsClaudeFile: false,
  isComparing: false,
  isSaved: false,
  leftSkills: [],
  skillPicks: {},
  areSkillsSaved: false,
};

let states: Readonly<Record<string, ProjectState>> = {};
const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

export function change(id: string, part: Partial<ProjectState>) {
  states = { ...states, [id]: { ...(states[id] ?? START), ...part } };
  listeners.forEach((listener) => listener());
}

const useStates = () => useSyncExternalStore(subscribe, () => states);

export const useProjectState = (id: string): ProjectState => useStates()[id] ?? START;

/** Only the clickable design turns it on, because there is nothing but made-up projects yet. */
export const OneSetupContext = createContext(false);

/** The projects whose agents follow different rules. */
export function useOpenProjects() {
  const all = useStates();
  const isOn = useContext(OneSetupContext);
  return SETUP_PROJECTS.filter(({ id, kind }) => isOn && kind !== 'tool' && !all[id]?.isSaved);
}

export const oneSetupPath = (project: string) => `/agents/one-setup/${project}`;
