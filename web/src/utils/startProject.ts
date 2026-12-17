import type { Project } from '../api/client';

/** The project of the traces that the AI runs of the console leave (the setting "Trace AI runs"). */
export const AI_TRACES_PROJECT = 'continua-ai';

/**
 * The project the console opens when the URL names none: the project with the
 * newest trace, else `default`, else the newest project (#704). The server
 * creates an empty `default` at start, so the newest project is often not the
 * one that holds the traces. The traces of the AI runs do not count, or each
 * question to the copilot would move the start to their project.
 */
export function pickStartProject(projects: readonly Project[]): Project | undefined {
  let newest: Project | undefined;
  for (const project of projects) {
    if (
      project.last_trace_at &&
      project.name !== AI_TRACES_PROJECT &&
      (!newest?.last_trace_at ||
        Date.parse(project.last_trace_at) > Date.parse(newest.last_trace_at))
    ) {
      newest = project;
    }
  }
  return newest ?? projects.find((project) => project.name === 'default') ?? projects[0];
}
