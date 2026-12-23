import { useMemo } from 'react';
import type { CodingSession } from '../../api/coding';
import { useLatestSessions } from './activity';
import { useCodingFacets } from './queries';
import { problemOf, whenInSentence, whenText } from './words';

/** How many colors the charts have. The projects with the most sessions have them. */
export const SERIES = 6;
const TINTS = [
  '#e07f6f',
  '#4aa3d9',
  '#8a93a6',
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

type Repository = CodingSession['repository'];

export interface Project extends Repository {
  /** What tells it from another project of the same name, for a small word beside the name. */
  hint?: string;
  lastUsed: string;
  /** Of its last session. */
  hadProblem: boolean;
}

/** The folders above a project, or its last use, but only when another project has its name. */
export const hintOf = ({ last_used_at, parent }: Repository): string | undefined =>
  parent ?? (last_used_at ? whenText(last_used_at) : undefined);

/** The name of a project that no other one has: "shop", "work/shop" or "shop, last used …". */
export function fullName({
  last_used_at,
  name,
  parent,
}: Pick<Repository, 'last_used_at' | 'name' | 'parent'>): string {
  if (parent) return `${parent.replace(/\/$/, '')}/${name}`;
  return last_used_at ? `${name}, last used ${whenInSentence(last_used_at)}` : name;
}

const NO_FILTER = {};

/** Every project that has a session, of any time. The one that was used last is the first. */
export function useProjects() {
  const { data, isError, isFetching, refetch } = useLatestSessions(NO_FILTER, 1);
  const projects = useMemo(
    () =>
      data?.projects.map(
        ({ repository, sessions }): Project => ({
          ...repository,
          hint: hintOf(repository),
          lastUsed: sessions[0].last_activity_at,
          hadProblem: problemOf(sessions[0]) !== undefined,
        })
      ),
    [data]
  );
  return { projects, isError, isFetching, refetch };
}

/** A project that nobody used for so long is folded away. */
export const UNUSED_DAYS = 30;

export const isUnused = (lastUsed: string) =>
  Date.now() - Date.parse(lastUsed) >= UNUSED_DAYS * 86_400_000;

/** Splits off the projects that few people look for. A pinned one is never among them. */
export function splitProjects(projects: readonly Project[], pins: readonly string[]) {
  const isAside = ({ id }: Project) => !pins.includes(id);
  // With nothing else to show, they are the list.
  const temporary = projects.every((project) => project.temporary)
    ? []
    : projects.filter((project) => project.temporary && isAside(project));
  const unused = projects.filter(
    (project) => !project.temporary && isUnused(project.lastUsed) && isAside(project)
  );
  const shown = projects.filter(
    (project) => !temporary.includes(project) && !unused.includes(project)
  );
  return { shown, temporary, unused };
}
