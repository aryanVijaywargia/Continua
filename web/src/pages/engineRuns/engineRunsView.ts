/** How often the runs console refreshes a live run. */
export const ENGINE_RUNS_POLL_MS = 5000;

export function plural(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`;
}
