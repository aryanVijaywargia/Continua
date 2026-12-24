/** How many colors a map has for the squares that are not empty. */
export const STEPS = 4;

/** One very busy day must not make all the others pale, so the strongest color starts earlier. */
export function usualMost(all: readonly number[]): number {
  const counts = all.filter((count) => count > 0).sort((a, b) => a - b);
  return Math.max(STEPS, counts[Math.floor((counts.length - 1) * 0.95)] ?? 0);
}
