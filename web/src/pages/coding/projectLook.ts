import { useMemo } from 'react';
import type { CodingSession } from '../../api/coding';
import { useLatestSessions } from './activity';
import { useCodingFacets } from './queries';

/** The projects with the most sessions have the colors of the charts. */
const SERIES = 4;
const TINTS = [
  '#d9578b',
  '#4aa3d9',
  '#8d9a3a',
  '#d2693c',
  '#5f9e54',
  '#7a7fe0',
  '#b98a5e',
  '#3f9d9d',
];

export interface ProjectLook {
  /** Of its icon. */
  tint: string;
  /** In a chart, where only a few series can be told apart. */
  color: string;
}

function tintOf(id: string): string {
  let sum = 0;
  for (const letter of id) sum = (sum * 31 + letter.charCodeAt(0)) >>> 0;
  return TINTS[sum % TINTS.length];
}

/** The colors of a project. They stay the same with each filter, so a color is one project. */
export function useProjectLook(): (id: string) => ProjectLook {
  const repositories = useCodingFacets().data?.repositories;
  return useMemo(() => {
    const first = (repositories ?? []).slice(0, SERIES).map(({ value }) => value);
    return (id) => {
      const place = first.indexOf(id);
      if (place === -1) return { tint: tintOf(id), color: 'var(--series-rest)' };
      const color = `var(--series-${place + 1})`;
      return { tint: color, color };
    };
  }, [repositories]);
}

/** Two letters of a name: of its first two words, or of its only one. */
export function lettersOf(name: string): string {
  const words = name.split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  const letters = words.length > 1 ? words[0][0] + words[1][0] : (words[0] ?? '?').slice(0, 2);
  return letters.toUpperCase();
}

export interface Project {
  id: string;
  name: string;
  /** What tells it from another project of the same name. */
  hint?: string;
  path?: string;
  lastUsed: string;
}

/** The name of the folder that a project is in. */
const folderAbove = (path = '') => path.split(/[\\/]/).at(-2) || undefined;

/**
 * What tells projects of one name apart: the folder above each. A project has no hint when its
 * folder is not known, or when the folders have the same name too.
 */
export function projectHints(
  repositories: ReadonlyArray<CodingSession['repository']>
): Map<string, string> {
  const hints = new Map<string, string>();
  for (const { id, name, path } of repositories) {
    const folder = folderAbove(path);
    const others = repositories
      .filter((other) => other.id !== id && other.name === name)
      .map((other) => folderAbove(other.path));
    if (folder && others.some(Boolean) && !others.includes(folder)) hints.set(id, folder);
  }
  return hints;
}

const NO_FILTER = {};

/** Every project that has a session, of any time. The one that was used last is the first. */
export function useProjects() {
  const { data, isError, isFetching, refetch } = useLatestSessions(NO_FILTER, 1);
  const projects = useMemo(() => {
    if (!data) return undefined;
    const hints = projectHints(data.projects.map(({ repository }) => repository));
    return data.projects.map(
      ({ repository: { id, name, path }, sessions }): Project => ({
        id,
        name,
        path,
        hint: hints.get(id),
        lastUsed: sessions[0].last_activity_at,
      })
    );
  }, [data]);
  return { projects, isError, isFetching, refetch };
}

/** A project that nobody used for so long is folded away. */
export const UNUSED_DAYS = 30;

export const isUnused = (lastUsed: string) =>
  Date.now() - Date.parse(lastUsed) >= UNUSED_DAYS * 86_400_000;

/** As it is read out, and in the labels of buttons. */
export const fullName = ({ hint, name }: Pick<Project, 'hint' | 'name'>) =>
  hint ? `${name} in ${hint}` : name;
