import { useQuery } from '@tanstack/react-query';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { ChevronDown, Menu, X } from 'lucide-react';
import {
  Link,
  NavLink,
  Outlet,
  useLocation,
  useMatch,
  useNavigate,
  useNavigationType,
} from 'react-router-dom';
import { fetchProjects, type Project } from '../api/client';
import { useAIEnabled } from '../hooks/useAIEnabled';
import { useMediaQuery } from '../hooks/useMediaQuery';
import { useTheme } from '../hooks/useTheme';
import type { InvestigateState } from '../pages/InvestigatePage';
import { BrandMark } from './BrandMark';
import { CommandPalette, type CommandPaletteCommand } from './CommandPalette';
import { ThemeMenu } from './ThemeMenu';
import {
  describeEngineStatus,
  engineHealthQueryOptions,
  isEngineUnavailable,
  type EngineStatus,
} from './ui/engineStatus';
import { EngineStatusPill } from './ui/EngineStatusPill';
import { PageErrorBoundary } from './ui/PageErrorBoundary';
import {
  buildProjectPath,
  getProjectIdFromSearchParams,
  mergeProjectIntoSearch,
} from '../utils/projectSearchParams';
import { pickStartProject } from '../utils/startProject';
import { serializeCopilotParam } from '../utils/traceDetailSearchParams';

interface NavItem {
  path: string;
  label: string;
  icon: ReactNode;
}

const WIDE_MEDIA_QUERY = '(min-width: 768px)';
const ENGINE_STATUS_POLL_MS = 30_000;
const EMPTY_PROJECTS: Project[] = [];

/** The coding agents belong to no project, so these pages and links carry no project. */
const CODING_PATH = '/agents';
const CODING_NAV: NavItem[] = [
  { path: CODING_PATH, label: 'Sessions', icon: <path d="M2.5 4l3 3-3 3M7.5 11.5h6" /> },
  {
    path: `${CODING_PATH}/findings`,
    label: 'Findings',
    icon: <path d="M4 14V2.5M4 3h8.5l-2 3 2 3H4" />,
  },
  {
    path: `${CODING_PATH}/extensions`,
    label: 'Skills and MCP servers',
    icon: <path d="M6 2v3M10 2v3M4 5h8v3a4 4 0 0 1-8 0zM8 12v2.5" />,
  },
  {
    path: `${CODING_PATH}/reader`,
    label: 'Reader',
    icon: <path d="M8 4C6.5 3 4.5 2.8 2.5 3v9.5c2-.2 4 0 5.5 1 1.5-1 3.5-1.2 5.5-1V3c-2-.2-4 0-5.5 1zM8 4v9.5" />,
  },
  // Ideas that the clickable design shows and no release has.
  ...(import.meta.env.MODE === 'design'
    ? [
        {
          path: `${CODING_PATH}/later`,
          label: 'Later',
          icon: <path d="M8 4.5V8l2.5 1.5M8 2a6 6 0 1 0 0 12A6 6 0 0 0 8 2z" />,
        },
      ]
    : []),
];

const OVERVIEW_NAV: NavItem = {
  path: '/dashboard',
  label: 'Overview',
  icon: <path d="M2.5 2.5H7V7H2.5zM9 2.5h4.5V7H9zM2.5 9H7v4.5H2.5zM9 9h4.5v4.5H9z" />,
};
const OBSERVABILITY_NAV: NavItem[] = [
  { path: '/traces', label: 'Traces', icon: <path d="M2.5 4h8M5 8h8.5M5 12h6" /> },
  { path: '/sessions', label: 'Sessions', icon: <path d="M2.5 3.5h11v7h-6l-3 2.5v-2.5h-2z" /> },
];
const INVESTIGATE_NAV: NavItem = {
  path: '/investigate',
  label: 'Investigate',
  icon: (
    <>
      <circle cx="7" cy="7" r="4.5" />
      <path d="M10.5 10.5l3 3" />
    </>
  ),
};
const ENGINE_RUNS_NAV: NavItem = {
  path: '/engine/runs',
  label: 'Runs',
  icon: <path d="M4.5 3v10l8-5z" />,
};
const ENGINE_POLICY_NAV: NavItem = {
  path: '/engine/policy',
  label: 'Policy',
  icon: <path d="M8 2l5 2v3.8c0 3-2 5-5 6.2-3-1.2-5-3.2-5-6.2V4zM6 8l1.5 1.5L10.2 6.6" />,
};
const SETTINGS_NAV: NavItem = {
  path: '/settings',
  label: 'Settings',
  icon: (
    <>
      <path d="M2.5 5h6M12.5 5h1M2.5 11h1M7.5 11h6" />
      <circle cx="10.5" cy="5" r="1.6" />
      <circle cx="5.5" cy="11" r="1.6" />
    </>
  ),
};

const LIST_PAGE_PATTERN = /^\/(traces|sessions|engine\/runs)$/;
/**
 * List URL keys that name a record of one project (a session, an engine run,
 * the selected trace or run), or a page of one project's list.
 */
const PROJECT_BOUND_LIST_PARAMS = [
  'session_id',
  'engine_run_id',
  'engine_parent_run_id',
  'engine_root_run_id',
  'trace',
  'run',
  'offset',
];

/**
 * What makes a page a new one. The chats of Investigate share one page: a new chat
 * gets its URL while its first question is on the way, and a remount would stop it.
 */
function pageKey(pathname: string): string {
  return pathname.startsWith(`${INVESTIGATE_NAV.path}/`) ? INVESTIGATE_NAV.path : pathname;
}

function isCodingPath(pathname: string): boolean {
  return pathname === CODING_PATH || pathname.startsWith(`${CODING_PATH}/`);
}

/**
 * The page a project switch opens. A trace, session, run or chat of the old project does
 * not exist in the new one, so a detail page gives way to its list (#410). A
 * list keeps its filters but drops what only the old project has.
 */
function projectSwitchPath(pathname: string, search: string, projectId: string): string {
  const detail = /^\/(traces|sessions|investigate)\//.exec(pathname);
  if (detail) {
    return buildProjectPath(`/${detail[1]}`, projectId);
  }
  if (isCodingPath(pathname)) {
    return buildProjectPath('/traces', projectId);
  }
  if (pathname === '/engine/runs/compare') {
    return buildProjectPath('/engine/runs', projectId);
  }
  if (!LIST_PAGE_PATTERN.test(pathname)) {
    return buildProjectPath(pathname, projectId);
  }
  const params = new URLSearchParams(search);
  PROJECT_BOUND_LIST_PARAMS.forEach((key) => params.delete(key));
  return `${pathname}${mergeProjectIntoSearch(params, projectId)}`;
}

/**
 * The console frame: rail, project dropdown, and command palette. The page
 * URL's project_id picks the project. The pages render only once the URL names
 * a listed project, so no page request goes out before the project is known
 * (#414).
 */
export function AppShell() {
  const location = useLocation();
  const navigate = useNavigate();
  const navigationType = useNavigationType();
  const shownPathname = useRef(location.pathname);
  const { setMode } = useTheme();
  const isWide = useMediaQuery(WIDE_MEDIA_QUERY);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [lastProjectId, setLastProjectId] = useState<string | undefined>();
  const currentProjectId = getProjectIdFromSearchParams(
    new URLSearchParams(location.search)
  );
  const projectsQuery = useQuery({
    queryKey: ['projects'],
    queryFn: fetchProjects,
  });
  const projects = projectsQuery.data?.projects ?? EMPTY_PROJECTS;
  const preferredProjectId = currentProjectId ?? lastProjectId;
  const selectedProjectId = (
    projects.find((project) => project.id === preferredProjectId) ?? pickStartProject(projects)
  )?.id;
  const onCodingPage = isCodingPath(location.pathname);
  const projectReady =
    selectedProjectId !== undefined && (onCodingPage || currentProjectId === selectedProjectId);

  // A link to another page opens it at its top. Back and forward keep the scroll
  // position that the browser restores, and a change of the search alone (a tab, a
  // filter, a selected row) stays where it is.
  useLayoutEffect(() => {
    if (shownPathname.current === location.pathname) {
      return;
    }
    shownPathname.current = location.pathname;
    if (navigationType === 'PUSH') {
      window.scrollTo(0, 0);
    }
  }, [location.pathname, navigationType]);

  useEffect(() => {
    setMobileOpen(false);
  }, [location.pathname, location.search]);

  useEffect(() => {
    if (selectedProjectId) {
      setLastProjectId(selectedProjectId);
    }
  }, [selectedProjectId]);

  useEffect(() => {
    if (onCodingPage || !selectedProjectId || currentProjectId === selectedProjectId) {
      return;
    }

    navigate(
      {
        pathname: location.pathname,
        search: mergeProjectIntoSearch(location.search, selectedProjectId),
        hash: location.hash,
      },
      { replace: true }
    );
  }, [
    currentProjectId,
    location.hash,
    location.pathname,
    location.search,
    navigate,
    onCodingPage,
    selectedProjectId,
  ]);

  const onTracePage = useMatch('/traces/:id') !== null;
  const onSessionPage = useMatch('/sessions/:id') !== null;
  const aiEnabled = useAIEnabled(projectReady);
  const copilotSubject = onTracePage ? 'trace' : onSessionPage ? 'session' : null;

  const commands = useMemo<CommandPaletteCommand[]>(() => {
    const go = (id: string, title: string, path: string, keywords: string[]) => ({
      id,
      title,
      keywords,
      action: () => navigate(buildProjectPath(path, selectedProjectId)),
    });

    return [
      ...(aiEnabled && copilotSubject
        ? [
            {
              id: 'ask-copilot',
              title: `Ask the copilot about this ${copilotSubject}`,
              keywords: ['ai', 'ask', 'copilot', 'why'],
              action: () =>
                navigate(
                  {
                    search: serializeCopilotParam(
                      new URLSearchParams(location.search),
                      true
                    ).toString(),
                  },
                  { replace: true, state: location.state }
                ),
            },
          ]
        : []),
      ...CODING_NAV.map(({ label, path }) => ({
        id: `go-coding-${path}`,
        title: `Go to Coding agents: ${label}`,
        keywords: ['navigate', 'coding', 'agents', 'claude', 'codex', 'gemini'],
        action: () => navigate(path),
      })),
      go('go-overview', 'Go to Overview', '/dashboard', ['home', 'overview', 'dashboard']),
      go('go-traces', 'Go to Traces', '/traces', ['navigate', 'traces']),
      go('go-sessions', 'Go to Sessions', '/sessions', ['navigate', 'sessions']),
      ...(aiEnabled
        ? [
            go('go-investigate', 'Go to Investigate', INVESTIGATE_NAV.path, [
              'ai',
              'ask',
              'chat',
              'investigate',
            ]),
          ]
        : []),
      go('go-engine-runs', 'Go to Engine runs', '/engine/runs', ['navigate', 'engine', 'runs']),
      go('go-engine-policy', 'Go to Policy', ENGINE_POLICY_NAV.path, [
        'navigate',
        'engine',
        'rules',
        'approval',
        'verdict',
      ]),
      go('go-engine-health', 'Go to Engine health', '/tools/engine-health', [
        'navigate',
        'engine',
        'health',
        'projector',
      ]),
      go('go-settings', 'Go to Settings', '/settings', ['navigate', 'settings', 'theme', 'token']),
      ...(['light', 'dark', 'system'] as const).map((mode) => ({
        id: `theme-${mode}`,
        title: `Theme: ${mode[0].toUpperCase()}${mode.slice(1)}`,
        keywords: ['theme', 'appearance', mode],
        action: () => setMode(mode),
      })),
    ];
  }, [
    aiEnabled,
    copilotSubject,
    location.search,
    location.state,
    navigate,
    selectedProjectId,
    setMode,
  ]);
  // The question goes into the field of the page, and the user sends it there.
  const askCommand = useCallback(
    (question: string): CommandPaletteCommand => ({
      id: 'ask-continua',
      title: `Ask Continua: ${question}`,
      action: () =>
        navigate(buildProjectPath(INVESTIGATE_NAV.path, selectedProjectId), {
          state: { question } satisfies InvestigateState,
        }),
    }),
    [navigate, selectedProjectId]
  );

  const engineHealthQuery = useQuery({
    ...engineHealthQueryOptions(selectedProjectId, ENGINE_STATUS_POLL_MS),
    enabled: projectReady,
  });
  const engineStatus = isEngineUnavailable(engineHealthQuery.error)
    ? undefined
    : describeEngineStatus(engineHealthQuery.data, engineHealthQuery.error);

  const handleProjectChange = (projectId: string) => {
    navigate(projectSwitchPath(location.pathname, location.search, projectId));
  };

  const content = onCodingPage ? (
    <PageErrorBoundary key={location.pathname} resetKey={location.pathname}>
      <Outlet />
    </PageErrorBoundary>
  ) : projectsQuery.isError ? (
    <ShellStateCard
      title="Project loading failed"
      message={projectsQuery.error.message}
      actions={
        <button
          type="button"
          className="app-button-primary"
          onClick={() => {
            void projectsQuery.refetch();
          }}
        >
          Retry
        </button>
      }
    />
  ) : projectsQuery.isSuccess && projects.length === 0 ? (
    <ShellStateCard
      title="No projects"
      message="The server creates the default project when it starts, and a client creates a project when it first names one in X-Continua-Project."
    />
  ) : projectReady ? (
    <PageErrorBoundary
      key={pageKey(location.pathname)}
      resetKey={`${location.pathname}?${currentProjectId}`}
    >
      <Outlet />
    </PageErrorBoundary>
  ) : (
    <ShellStateCard title="Loading projects" message="Loading the project list." />
  );

  const projectSwitcher = (label: string) =>
    projects.length > 0 ? (
      <ProjectSelect
        label={label}
        projects={projects}
        selectedProjectId={selectedProjectId}
        onProjectChange={handleProjectChange}
      />
    ) : null;
  const railNav = (label: string) => (
    <RailNav
      aiEnabled={aiEnabled}
      engineStatus={engineStatus}
      label={label}
      projectId={selectedProjectId}
      projectSwitcher={projectSwitcher(label === 'Primary' ? 'Active project' : 'Project')}
    />
  );

  return (
    <div className="console-theme app-shell-enter min-h-screen bg-ground text-fg">
      {isWide ? (
        <aside className="fixed inset-y-0 left-0 z-50 flex w-52 flex-col gap-3.5 border-r border-line-strong bg-rail px-2.5 pb-3 pt-3.5">
          <div className="flex items-center gap-2">
            <BrandLink projectId={selectedProjectId} />
            <span className="flex-1" />
            <ThemeMenu />
          </div>
          <CommandPalette commands={commands} textCommand={aiEnabled ? askCommand : undefined} />
          {railNav('Primary')}
        </aside>
      ) : (
        <header className="sticky top-0 z-40 flex h-11 items-center gap-2 border-b border-line-strong bg-rail px-3">
          <button
            type="button"
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] border border-line-strong text-fg-2"
            aria-label="Open navigation"
            onClick={() => setMobileOpen(true)}
          >
            <Menu className="h-4 w-4" />
          </button>
          <BrandLink projectId={selectedProjectId} />
          <div className="ml-auto flex min-w-0 items-center gap-1">
            <div className="w-36 min-w-0">
              <CommandPalette commands={commands} textCommand={aiEnabled ? askCommand : undefined} />
            </div>
            <ThemeMenu />
          </div>
        </header>
      )}

      <div className={`min-h-screen ${isWide ? 'ml-52' : ''}`}>
        <main className={`flex flex-col ${isWide ? 'min-h-screen' : 'min-h-[calc(100vh-44px)]'}`}>
          {content}
        </main>
      </div>

      {!isWide && mobileOpen ? (
        <div className="app-overlay-enter fixed inset-0 z-[70]">
          <button
            type="button"
            aria-label="Close navigation"
            className="absolute inset-0 bg-black/40"
            onClick={() => setMobileOpen(false)}
          />
          <aside className="app-drawer-enter relative flex h-full w-64 max-w-[88vw] flex-col gap-3.5 border-r border-line-strong bg-rail px-2.5 pb-3 pt-3.5">
            <div className="flex items-center gap-2">
              <BrandLink projectId={selectedProjectId} />
              <span className="flex-1" />
              <button
                type="button"
                aria-label="Close navigation"
                className="inline-flex h-7 w-7 items-center justify-center rounded-[3px] border border-line-strong text-fg-2"
                onClick={() => setMobileOpen(false)}
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            {railNav('Mobile primary')}
          </aside>
        </div>
      ) : null}
    </div>
  );
}

function BrandLink({ projectId }: { projectId?: string }) {
  return (
    <Link
      to={buildProjectPath('/traces', projectId)}
      aria-label="Go to traces"
      className="flex min-w-0 items-center gap-2 px-1.5 text-fg hover:opacity-80"
    >
      <BrandMark />
      <span className="font-condensed text-lg font-semibold tracking-[-0.01em]">Continua</span>
    </Link>
  );
}

function ProjectSelect({
  label,
  onProjectChange,
  projects,
  selectedProjectId,
}: {
  label: string;
  onProjectChange: (projectId: string) => void;
  projects: Array<{ id: string; name: string }>;
  selectedProjectId?: string;
}) {
  return (
    <label className="relative block">
      <span className="sr-only">{label}</span>
      <select
        value={selectedProjectId ?? ''}
        onChange={(event) => onProjectChange(event.target.value)}
        className="h-8 w-full appearance-none truncate rounded-[3px] border border-line-strong bg-panel pl-2 pr-7 text-[13px] font-medium text-fg outline-none"
      >
        {projects.map((project) => (
          <option key={project.id} value={project.id}>
            {project.name}
          </option>
        ))}
      </select>
      <ChevronDown className="pointer-events-none absolute right-2 top-2 h-4 w-4 text-fg-3" />
    </label>
  );
}

const RAIL_LINK_CLASS =
  'flex items-center gap-[9px] rounded-[3px] px-2 py-[7px] text-fg-2 hover:bg-hover aria-[current=page]:bg-sel aria-[current=page]:font-semibold aria-[current=page]:text-fg aria-[current=page]:shadow-[inset_3px_0_0_var(--mark)]';

function RailLink({ item, projectId }: { item: NavItem; projectId?: string }) {
  return (
    <NavLink
      to={buildProjectPath(item.path, projectId)}
      end={item.path === '/dashboard' || item.path === CODING_PATH}
      className={RAIL_LINK_CLASS}
    >
      <svg
        viewBox="0 0 16 16"
        aria-hidden="true"
        className="h-4 w-4 shrink-0 fill-none stroke-current"
        strokeWidth={1.4}
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        {item.icon}
      </svg>
      {item.label}
    </NavLink>
  );
}

function RailGroup({
  children,
  note,
  title,
}: {
  children: ReactNode;
  note?: string;
  title: string;
}) {
  return (
    <div role="group" aria-label={title} className="flex flex-col gap-px">
      <div className="flex items-center gap-1.5 px-2 py-1 text-xs text-fg-3">
        {title}
        {note ? <span className="rounded-sm border border-line-strong px-1 text-[11px]">{note}</span> : null}
      </div>
      {children}
    </div>
  );
}

function RailNav({
  aiEnabled,
  engineStatus,
  label,
  projectId,
  projectSwitcher,
}: {
  aiEnabled: boolean;
  engineStatus?: EngineStatus;
  label: string;
  projectId?: string;
  projectSwitcher: ReactNode;
}) {
  return (
    <nav aria-label={label} className="flex min-h-0 flex-1 flex-col gap-3.5 overflow-y-auto">
      <RailGroup title="Coding agents">
        {CODING_NAV.map((item) => (
          <RailLink key={item.path} item={item} />
        ))}
      </RailGroup>
      <RailGroup title="Your own agents">
        {projectSwitcher ? <div className="px-2 pb-1.5 pt-0.5">{projectSwitcher}</div> : null}
        <RailLink item={OVERVIEW_NAV} projectId={projectId} />
        {OBSERVABILITY_NAV.map((item) => (
          <RailLink key={item.path} item={item} projectId={projectId} />
        ))}
        {aiEnabled ? <RailLink item={INVESTIGATE_NAV} projectId={projectId} /> : null}
      </RailGroup>
      <RailGroup title="Engine" note="preview">
        <RailLink item={ENGINE_RUNS_NAV} projectId={projectId} />
        <RailLink item={ENGINE_POLICY_NAV} projectId={projectId} />
      </RailGroup>
      <div className="mt-auto flex flex-col gap-px">
        {engineStatus ? (
          <NavLink
            to={buildProjectPath('/tools/engine-health', projectId)}
            title="Open engine health"
            className={RAIL_LINK_CLASS}
          >
            <EngineStatusPill status={engineStatus} />
          </NavLink>
        ) : null}
        <RailLink item={SETTINGS_NAV} projectId={projectId} />
      </div>
    </nav>
  );
}

function ShellStateCard({
  actions,
  message,
  title,
}: {
  actions?: ReactNode;
  message: string;
  title: string;
}) {
  return (
    <section className="m-6 max-w-3xl rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] p-6">
      <div className="text-[11px] font-semibold uppercase tracking-[0.12em] text-[var(--c-text-muted)]">
        Operator workspace
      </div>
      <h1 className="mt-3 text-2xl font-bold text-[var(--c-text-primary)]">
        {title}
      </h1>
      <p className="mt-3 text-sm leading-6 text-[var(--c-text-secondary)]">
        {message}
      </p>
      {actions ? <div className="mt-5 flex flex-wrap gap-2">{actions}</div> : null}
    </section>
  );
}
