import { useMemo } from 'react';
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
