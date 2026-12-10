import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { ChevronDown, Menu, Moon, Sun, X } from 'lucide-react';
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom';
import {
  clearApiKey,
  fetchEngineHealth,
  fetchProjects,
  getFallbackProjectApiKey,
  getApiKey,
  getKnownProjectApiKey,
  isAuthError,
  isEngineApiDisabled,
  LOCAL_API_KEY_CHANGED_EVENT,
  rememberProjectApiKey,
  setApiKey,
  setSelectedProjectIdProvider,
} from '../api/client';
import { useOperatorAuth, useRuntimeAuth } from '../auth/runtime';
import { useMediaQuery } from '../hooks/useMediaQuery';
import { useTheme } from '../hooks/useTheme';
import { BrandMark } from './BrandMark';
import { CommandPalette, type CommandPaletteCommand } from './CommandPalette';
import { describeEngineStatus, type EngineStatus } from './ui/engineStatus';
import { EngineStatusPill } from './ui/EngineStatusPill';
import {
  buildProjectPath,
  getProjectIdFromSearchParams,
} from '../utils/projectSearchParams';

interface NavItem {
  path: string;
  label: string;
  icon: ReactNode;
}

const RUN_LOCALLY_DOCS_URL =
  'https://www.continua.in/docs/guides/installation';
const WIDE_MEDIA_QUERY = '(min-width: 768px)';
const ENGINE_STATUS_POLL_MS = 30_000;

const OVERVIEW_NAV: NavItem = {
  path: '/dashboard',
  label: 'Overview',
  icon: <path d="M2.5 2.5H7V7H2.5zM9 2.5h4.5V7H9zM2.5 9H7v4.5H2.5zM9 9h4.5v4.5H9z" />,
};
const OBSERVABILITY_NAV: NavItem[] = [
  { path: '/traces', label: 'Traces', icon: <path d="M2.5 4h8M5 8h8.5M5 12h6" /> },
  { path: '/sessions', label: 'Sessions', icon: <path d="M2.5 3.5h11v7h-6l-3 2.5v-2.5h-2z" /> },
];
const ENGINE_RUNS_NAV: NavItem = {
  path: '/engine/runs',
  label: 'Runs',
  icon: <path d="M4.5 3v10l8-5z" />,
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

export function AppShell() {
  const location = useLocation();
  const navigate = useNavigate();
  const runtimeAuth = useRuntimeAuth();
  const { isAuthenticated } = useOperatorAuth();
  const { resolvedTheme, setMode, toggleTheme } = useTheme();
  const isWide = useMediaQuery(WIDE_MEDIA_QUERY);
  const isPublicDemo = runtimeAuth.public_demo_enabled === true;
  const publicDemoLabel = runtimeAuth.public_demo_label ?? 'Sample data';
  const isProjectsRoute = location.pathname === '/projects';
  const canAttemptProjectBootstrap =
    runtimeAuth.status === 'ready' &&
    !isAuthenticated &&
    isProjectsRoute;
  const [mobileOpen, setMobileOpen] = useState(false);
  const [lastProjectId, setLastProjectId] = useState<string | undefined>();
  const [localAuthVersion, setLocalAuthVersion] = useState(0);
  const currentProjectId = getProjectIdFromSearchParams(
    new URLSearchParams(location.search)
  );
  const projectsQuery = useQuery({
    queryKey: ['projects', localAuthVersion],
    queryFn: fetchProjects,
    enabled: !isPublicDemo && (isAuthenticated || canAttemptProjectBootstrap),
    retry: false,
  });
  const projects = useMemo(
    () => projectsQuery.data?.projects ?? [],
    [projectsQuery.data?.projects]
  );
  const effectiveProjectId = currentProjectId ?? lastProjectId;
  const selectedProject =
    projects.find((project) => project.id === effectiveProjectId) ??
    projects[0] ??
    null;
  const selectedProjectId = selectedProject?.id;

  useEffect(() => {
    setMobileOpen(false);
  }, [location.pathname, location.search]);

  const queryClient = useQueryClient();
  useEffect(() => {
    const handleLocalAuthChange = () => {
      setLastProjectId(undefined);
      setLocalAuthVersion((version) => version + 1);
      // Cascade the auth change to every cache entry that scopes data by the
      // current API key so page-level queries (e.g. ProjectsPage's separate
      // ['projects'] query) refetch under the new auth instead of staying
      // stuck on a stale 401.
      queryClient.invalidateQueries({ queryKey: ['projects'] });
    };

    window.addEventListener(LOCAL_API_KEY_CHANGED_EVENT, handleLocalAuthChange);
    return () => {
      window.removeEventListener(LOCAL_API_KEY_CHANGED_EVENT, handleLocalAuthChange);
    };
  }, [queryClient]);

  const staleKeyClearedFor = useRef<number | null>(null);
  useEffect(() => {
    if (isPublicDemo || !projectsQuery.error) {
      return;
    }
    if (!isAuthError(projectsQuery.error)) {
      return;
    }
    if (staleKeyClearedFor.current === localAuthVersion) {
      return;
    }
    if (!getApiKey()) {
      return;
    }
    staleKeyClearedFor.current = localAuthVersion;
    const currentLocalKey = getApiKey();
    const fallbackKey = getFallbackProjectApiKey(currentLocalKey);
    if (fallbackKey) {
      setApiKey(fallbackKey);
      return;
    }
    clearApiKey();
  }, [
    isPublicDemo,
    localAuthVersion,
    projectsQuery.error,
  ]);

  useEffect(() => {
    if (selectedProjectId) {
      setLastProjectId(selectedProjectId);
    }
  }, [selectedProjectId]);

  useEffect(() => {
    if (isPublicDemo || !projectsQuery.isSuccess) {
      return;
    }

    const currentLocalKey = getApiKey();
    if (!currentLocalKey) {
      return;
    }

    const authenticatedProjectId =
      projectsQuery.data.authenticated_project_id ??
      (projects.length === 1 ? projects[0]?.id : undefined);
    if (
      !authenticatedProjectId ||
      getKnownProjectApiKey(authenticatedProjectId) === currentLocalKey
    ) {
      return;
    }

    // The API identifies the project that owns the active local key. The
    // single-project fallback covers older servers that do not expose that
    // metadata yet.
    rememberProjectApiKey(authenticatedProjectId, currentLocalKey);
  }, [isPublicDemo, projects, projectsQuery.data, projectsQuery.isSuccess]);

  useEffect(() => {
    if (isPublicDemo) {
      setSelectedProjectIdProvider(null);
      return () => setSelectedProjectIdProvider(null);
    }

    setSelectedProjectIdProvider(() => selectedProjectId ?? null);
    return () => setSelectedProjectIdProvider(null);
  }, [isPublicDemo, selectedProjectId]);

  useEffect(() => {
    if (
      isPublicDemo ||
      !projectsQuery.isSuccess ||
      !selectedProjectId ||
      projects.length === 0 ||
      currentProjectId === selectedProjectId
    ) {
      return;
    }

    const nextParams = new URLSearchParams(location.search);
    nextParams.set('project_id', selectedProjectId);
    navigate(
      {
        pathname: location.pathname,
        search: `?${nextParams.toString()}`,
      },
      { replace: true }
    );
  }, [
    currentProjectId,
    isPublicDemo,
    location.pathname,
    location.search,
    navigate,
    projects.length,
    projectsQuery.isSuccess,
    selectedProjectId,
  ]);

  useEffect(() => {
    if (
      isPublicDemo ||
      !projectsQuery.isSuccess ||
      projects.length !== 0 ||
      isProjectsRoute
    ) {
      return;
    }

    navigate('/projects', { replace: true });
  }, [
    isProjectsRoute,
    isPublicDemo,
    navigate,
    projects.length,
    projectsQuery.isSuccess,
  ]);

  const commands = useMemo<CommandPaletteCommand[]>(() => {
    const go = (id: string, title: string, path: string, keywords: string[]) => ({
      id,
      title,
      keywords,
      action: () => navigate(buildProjectPath(path, selectedProjectId)),
    });

    return [
      go('go-overview', 'Go to Overview', '/dashboard', ['home', 'overview', 'dashboard']),
      go('go-traces', 'Go to Traces', '/traces', ['navigate', 'traces']),
      go('go-sessions', 'Go to Sessions', '/sessions', ['navigate', 'sessions']),
      go('go-engine-runs', 'Go to Engine runs', '/engine/runs', ['navigate', 'engine', 'runs']),
      go('go-engine-health', 'Go to Engine health', '/tools/engine-health', [
        'navigate',
        'engine',
        'health',
        'projector',
      ]),
      go('go-projects', 'Go to Projects', '/projects', ['navigate', 'projects', 'keys']),
      ...(isPublicDemo
        ? []
        : [go('go-settings', 'Go to Settings', '/settings', ['navigate', 'settings', 'theme', 'auth'])]),
      ...(['light', 'dark', 'system'] as const).map((mode) => ({
        id: `theme-${mode}`,
        title: `Theme: ${mode[0].toUpperCase()}${mode.slice(1)}`,
        keywords: ['theme', 'appearance', mode],
        action: () => setMode(mode),
      })),
    ];
  }, [isPublicDemo, navigate, selectedProjectId, setMode]);
  const projectsReady = isPublicDemo
    ? true
    : projectsQuery.isSuccess &&
      (projects.length === 0 || selectedProject !== null);
  const projectsErrorMessage =
    projectsQuery.error instanceof Error
      ? projectsQuery.error.message
      : 'Failed to load projects.';

  const engineHealthQuery = useQuery({
    // Same key as EngineHealthPage, so both read one cache entry.
    queryKey: ['engine-health', currentProjectId ?? null],
    queryFn: fetchEngineHealth,
    // The public demo allowlist has no /v1/engine/health, so it would 401.
    enabled: !isPublicDemo && projectsReady && selectedProjectId !== undefined,
    refetchInterval: (query) =>
      isEngineApiDisabled(query.state.error) || isAuthError(query.state.error)
        ? false
        : ENGINE_STATUS_POLL_MS,
  });
  const engineStatus = describeEngineStatus(engineHealthQuery.data, engineHealthQuery.error);

  const handleProjectChange = (projectId: string) => {
    const nextParams = new URLSearchParams(location.search);
    nextParams.set('project_id', projectId);
    navigate(
      {
        pathname: location.pathname,
        search: `?${nextParams.toString()}`,
      },
      { replace: false }
    );
  };

  const content = isPublicDemo ? (
    <Outlet />
  ) : canAttemptProjectBootstrap ? (
    <Outlet />
  ) : !isAuthenticated ? (
    <ShellStateCard
      title="Local API key required"
      message="Enter a project API key to load the local debugger workspace."
    />
  ) : projectsQuery.isError ? (
    <ShellStateCard
      title="Project loading failed"
      message={projectsErrorMessage}
      actions={
        <>
          <button
            type="button"
            className="app-button-primary"
            onClick={() => {
              void projectsQuery.refetch();
            }}
          >
            Retry
          </button>
          <Link to="/settings" className="app-button-secondary">
            Open settings
          </Link>
        </>
      }
    />
  ) : projectsQuery.isPending || !projectsReady ? (
    <ShellStateCard
      title="Loading projects"
      message="Resolving the project list for this operator session."
    />
  ) : projects.length === 0 && isProjectsRoute ? (
    <Outlet />
  ) : projects.length === 0 ? (
    <ShellStateCard
      title="No projects available"
      message="Create a project to get an API key and start loading the debugger workspace."
    />
  ) : (
    <Outlet />
  );

  const showProjectSwitcher = !isPublicDemo && projects.length > 1;
  const projectSwitcher = (label: string) =>
    showProjectSwitcher ? (
      <ProjectSelect
        label={label}
        projects={projects}
        selectedProjectId={selectedProject?.id}
        onProjectChange={handleProjectChange}
      />
    ) : null;
  const themeToggle = (
    <button
      type="button"
      title="Toggle theme"
      aria-label="Toggle theme"
      className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg"
      onClick={toggleTheme}
    >
      {resolvedTheme === 'dark' ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
    </button>
  );
  const railNav = (label: string) => (
    <RailNav
      engineStatus={engineStatus}
      isPublicDemo={isPublicDemo}
      label={label}
      projectId={selectedProjectId}
    />
  );

  return (
    <div className="console-theme app-shell-enter min-h-screen bg-ground text-fg">
      {isWide ? (
        <aside className="fixed inset-y-0 left-0 z-50 flex w-52 flex-col gap-3.5 border-r border-line-strong bg-rail px-2.5 pb-3 pt-3.5">
          <div className="flex items-center gap-2">
            <BrandLink />
            <span className="flex-1" />
            {themeToggle}
          </div>
          {projectSwitcher('Active project')}
          <CommandPalette commands={commands} />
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
          <BrandLink />
          <div className="ml-auto flex min-w-0 items-center gap-1">
            <div className="w-36 min-w-0">
              <CommandPalette commands={commands} />
            </div>
            {themeToggle}
          </div>
        </header>
      )}

      <div className={`min-h-screen ${isWide ? 'ml-52' : ''}`}>
        <main className={`flex flex-col ${isWide ? 'min-h-screen' : 'min-h-[calc(100vh-44px)]'}`}>
          {isPublicDemo ? (
            <PublicDemoBanner label={publicDemoLabel} docsHref={RUN_LOCALLY_DOCS_URL} />
          ) : null}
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
              <BrandLink />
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
            {projectSwitcher('Project')}
            {railNav('Mobile primary')}
          </aside>
        </div>
      ) : null}
    </div>
  );
}

function BrandLink() {
  return (
    <Link
      to="/"
      aria-label="Go to landing page"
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
      end={item.path === '/dashboard'}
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

function RailNav({
  engineStatus,
  isPublicDemo,
  label,
  projectId,
}: {
  engineStatus: EngineStatus;
  isPublicDemo: boolean;
  label: string;
  projectId?: string;
}) {
  return (
    <nav aria-label={label} className="flex min-h-0 flex-1 flex-col gap-3.5 overflow-y-auto">
      <div className="flex flex-col gap-px">
        <RailLink item={OVERVIEW_NAV} projectId={projectId} />
        {OBSERVABILITY_NAV.map((item) => (
          <RailLink key={item.path} item={item} projectId={projectId} />
        ))}
      </div>
      <div className="flex flex-col gap-px">
        <div className="flex items-center gap-1.5 px-2 py-1 text-[11px] uppercase tracking-[0.06em] text-fg-3">
          Engine
          <span className="rounded-sm border border-line-strong px-1 normal-case tracking-normal">
            preview
          </span>
        </div>
        <RailLink item={ENGINE_RUNS_NAV} projectId={projectId} />
      </div>
      {isPublicDemo ? null : (
        <div className="mt-auto flex flex-col gap-px">
          <NavLink
            to={buildProjectPath('/tools/engine-health', projectId)}
            title="Open engine health"
            className={RAIL_LINK_CLASS}
          >
            <EngineStatusPill status={engineStatus} />
          </NavLink>
          <RailLink item={SETTINGS_NAV} projectId={projectId} />
        </div>
      )}
    </nav>
  );
}

function PublicDemoBanner({
  docsHref,
  label,
}: {
  docsHref: string;
  label: string;
}) {
  return (
    <section className="flex flex-col gap-3 border-b border-[var(--c-border)] bg-[var(--c-accent-faint)] px-6 py-3 sm:flex-row sm:items-center sm:justify-between">
      <div>
        <div className="text-[11px] font-semibold uppercase tracking-[0.12em] text-[var(--c-accent-text)]">
          {label}
        </div>
        <p className="mt-1 text-[13px] leading-5 text-[var(--c-text-secondary)]">
          Read-only demo: sample traces are hosted here for exploration. Run Continua locally to inspect your own traces.
        </p>
      </div>
      <a
        href={docsHref}
        target="_blank"
        rel="noreferrer"
        className="app-button-secondary whitespace-nowrap"
      >
        Run locally
      </a>
    </section>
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
