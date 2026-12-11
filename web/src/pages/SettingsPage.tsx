import { useId, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, Navigate, useLocation } from 'react-router-dom';
import { useTheme } from '../hooks/useTheme';
import { useOperatorAuth, useRuntimeAuth } from '../auth/runtime';
import { PageHeader } from '../components/ui/PageHeader';
import {
  buildProjectOnlySearch,
  getProjectIdFromSearchParams,
} from '../utils/projectSearchParams';
import { AccessSection } from './settings/AccessSection';
import { ProjectsSection } from './settings/ProjectsSection';
import { projectsQuery } from './settings/projectsQuery';
import { PROJECTION_REPAIR_ID } from './EngineProjectionRepair';

const THEME_OPTIONS = [
  { id: 'light', label: 'Light' },
  { id: 'dark', label: 'Dark' },
  { id: 'system', label: 'System' },
] as const;

export function SettingsPage() {
  const location = useLocation();
  const runtimeAuth = useRuntimeAuth();
  const { mode, resolvedTheme, setMode } = useTheme();
  const projectId = getProjectIdFromSearchParams(new URLSearchParams(location.search));

  if (runtimeAuth.public_demo_enabled) {
    return <Navigate to="/dashboard" replace />;
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        title="Settings"
        actions={
          <span className="text-xs text-fg-3">Projects are now a part of this page.</span>
        }
      />

      <div className="flex max-w-[980px] flex-col px-5 pb-8 pt-2">
        <SettingsSection
          id="projects"
          title="Projects"
          description="Projects isolate trace data. Each project has its own API key."
        >
          <ProjectsSection />
        </SettingsSection>

        <SettingsSection
          id="access"
          title="Access"
          description="Local self-host access uses a project API key. The key stays in this browser."
        >
          <AccessSection />
        </SettingsSection>

        <SettingsSection
          title="Appearance"
          description="The theme applies to the console and the landing page."
        >
          <div
            role="group"
            aria-label="Theme"
            className="inline-flex overflow-hidden rounded-[3px] border border-line-strong"
          >
            {THEME_OPTIONS.map((option) => {
              const active = mode === option.id;

              return (
                <button
                  key={option.id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setMode(option.id)}
                  className={`border-l border-line-strong px-3.5 py-1.5 first:border-l-0 ${
                    active ? 'bg-sel font-semibold text-fg' : 'text-fg-2 hover:bg-hover hover:text-fg'
                  }`}
                >
                  {option.label}
                </button>
              );
            })}
          </div>
          {mode === 'system' ? (
            <p className="mt-2 text-xs text-fg-3">
              Follows this device. The {resolvedTheme} theme is in use now.
            </p>
          ) : null}
        </SettingsSection>

        <SettingsSection
          title="Operations"
          description="Operator tools for maintaining engine projections."
        >
          <Link
            className="block rounded-[3px] border border-line-strong bg-panel px-3.5 py-2.5 hover:bg-hover"
            to={{
              pathname: '/tools/engine-health',
              search: buildProjectOnlySearch(projectId),
              hash: PROJECTION_REPAIR_ID,
            }}
          >
            <span className="block font-medium text-fg">Engine projection repair</span>
            <span className="mt-0.5 block text-xs text-fg-2">
              Re-run engine projections for stale or expired runs.
            </span>
          </Link>
        </SettingsSection>
      </div>
    </div>
  );
}

/**
 * The old Projects page route. Before this browser has a key, or before the
 * server has a project, AppShell and the API-key gate open only `/projects`,
 * so Settings renders here for the first project. After that it redirects to
 * the Projects section of Settings and keeps the query (`project_id`).
 */
export function ProjectsRoute() {
  const location = useLocation();
  const { isAuthenticated } = useOperatorAuth();
  const { data, isPending } = useQuery({ ...projectsQuery, enabled: isAuthenticated });

  if (isAuthenticated && isPending) {
    return null;
  }
  if (isAuthenticated && data && data.projects.length > 0) {
    return (
      <Navigate
        replace
        to={{ pathname: '/settings', search: location.search, hash: '#projects' }}
      />
    );
  }
  return <SettingsPage />;
}

function SettingsSection({
  children,
  description,
  id,
  title,
}: {
  children: ReactNode;
  description: string;
  id?: string;
  title: string;
}) {
  const headingId = useId();

  return (
    <section
      id={id}
      aria-labelledby={headingId}
      className="flex scroll-mt-4 flex-wrap gap-x-10 gap-y-3 border-t border-line-strong py-[22px] first:border-t-0"
    >
      <div className="flex min-w-0 flex-[1_1_220px] flex-col gap-1.5">
        <h2 id={headingId} className="m-0 text-[15px] font-semibold text-fg">
          {title}
        </h2>
        <p className="m-0 max-w-[34ch] text-xs text-fg-2">{description}</p>
      </div>
      <div className="min-w-0 flex-[3_1_480px]">{children}</div>
    </section>
  );
}
