import type { Ref } from 'react';
import { X } from 'lucide-react';
import { useLocation } from 'react-router-dom';
import type { CodingAgentId } from '../../../api/coding';
import { focusPage } from '../focusPage';
import { Segmented } from '../kit';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, useProjectLook, useProjects } from '../projectLook';
import { useCodingFacets } from '../queries';
import { useScopeName } from '../useScopeName';
import { PERIODS, useCodingView } from '../view';
import { AGENT_NAMES, PATHS } from '../words';

const ALL_AGENTS = 'all';
/** What comes back does so over weeks, so these pages look at all the time. */
const ALL_TIME = [PATHS.suggestions, PATHS.evals];
/** No number on these pages is about the chosen projects, period or agent. */
const NO_FILTERS = [PATHS.connect, PATHS.settings, PATHS.oneSetup];
/** With more projects than this, the bar says how many there are. */
const NAMED = 3;

/** The title of the page, and what every number on it is about. */
export function TopBar({ place }: { place: Ref<HTMLDivElement> }) {
  const { advanced, agent, period, setAgent, setPeriod } = useCodingView();
  const { pathname, search } = useLocation();
  const isHere = (path: string) => pathname === path || pathname.startsWith(`${path}/`);
  const agents = (useCodingFacets().data?.agents ?? []).map(({ value }) => value as CodingAgentId);
  // The lists of these pages are about all sessions, and their overviews about the chosen time.
  const isAllTime =
    ALL_TIME.some(isHere) ||
    ([PATHS.skills, PATHS.tools].some((path) => path === pathname)
      ? /[?&]show=all\b/.test(search)
      : !advanced && isHere(PATHS.skills));
  const hasFilters = !NO_FILTERS.some(isHere);

  return (
    <div className="flex min-h-[53px] flex-wrap items-center gap-x-2.5 gap-y-2 border-b border-line bg-ground px-3 py-2.5 md:px-6">
      <div ref={place} className="flex min-w-0 items-center gap-2" />
      {hasFilters ? (
        <>
          <Projects />
          <span className="flex-1" />
          {agents.length > 1 ? (
            <Segmented
              label="Agent"
              value={agent ?? ALL_AGENTS}
              onChange={(value) => setAgent(value === ALL_AGENTS ? undefined : value)}
              options={[
                { value: ALL_AGENTS, label: 'All agents' },
                ...agents.map((value) => ({
                  value,
                  label: AGENT_NAMES[value],
                })),
              ]}
            />
          ) : null}
          {isAllTime ? (
            <span className="text-xs text-fg-3">All time</span>
          ) : (
            <Segmented
              label="Period"
              value={period}
              onChange={setPeriod}
              options={PERIODS.map(({ id, label }) => ({ value: id, label }))}
            />
          )}
        </>
      ) : null}
    </div>
  );
}

/** The chosen projects. A click on one takes it out. */
function Projects() {
  const { projects, setProjects } = useCodingView();
  const scopeName = useScopeName();
  const lookOf = useProjectLook();
  const known = useProjects().projects;
  if (projects.length === 0 || projects.length > NAMED) {
    return <span className="text-xs text-fg-3">{scopeName}</span>;
  }
  return projects.map((id) => {
    const project = known?.find((each) => each.id === id);
    const name = project?.name ?? '1 project';
    return (
      <button
        key={id}
        type="button"
        aria-label={`Leave out ${project ? fullName(project) : name}`}
        onClick={() => {
          setProjects(projects.filter((other) => other !== id));
          focusPage();
        }}
        className="inline-flex min-h-[28px] min-w-0 items-center gap-1.5 rounded-[6px] bg-sel px-2 text-xs font-medium text-fg hover:bg-bar max-md:min-h-[40px]"
      >
        <ProjectIcon name={name} size={14} tint={lookOf(id).tint} />
        <ProjectName name={name} hint={project?.hint} />
        <X aria-hidden="true" className="h-3 w-3 shrink-0 text-fg-3" />
      </button>
    );
  });
}
