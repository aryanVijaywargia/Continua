import { Link, useLocation } from 'react-router-dom';
import { forgetAccessToken, getAccessToken } from '../api/client';
import { Btn } from '../components/DebuggerKit';
import { useDocumentTitle } from '../hooks/useDocumentTitle';
import { useTheme } from '../hooks/useTheme';
import { PageHeader } from '../components/ui/PageHeader';
import {
  buildProjectOnlySearch,
  getProjectIdFromSearchParams,
} from '../utils/projectSearchParams';
import { PROJECTION_REPAIR_ID } from './EngineProjectionRepair';
import { AISettingsSection } from './settings/AISettingsSection';
import { ProviderKeysSection } from './settings/ProviderKeysSection';
import { SemanticSearchSection } from './settings/SemanticSearchSection';
import { SettingsSection } from './settings/SettingsSection';

const THEME_OPTIONS = [
  { id: 'light', label: 'Light' },
  { id: 'dark', label: 'Dark' },
  { id: 'system', label: 'System' },
] as const;

export function SettingsPage() {
  useDocumentTitle('Settings');
  const location = useLocation();
  const { mode, resolvedTheme, setMode } = useTheme();
  const projectId = getProjectIdFromSearchParams(new URLSearchParams(location.search));

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader description="Console preferences and operator tools." title="Settings" />

      <div className="flex max-w-[980px] flex-col px-5 pb-8 pt-2">
        <SettingsSection
          title="Appearance"
          description="The theme applies to the whole console."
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

        <AISettingsSection projectId={projectId} />
        <SemanticSearchSection projectId={projectId} />
        <ProviderKeysSection projectId={projectId} />

        {getAccessToken() ? (
          <SettingsSection
            title="Access token"
            description="This browser tab sends the server's access token with each request."
          >
            <Btn kind="secondary" size="sm" onClick={forgetAccessToken}>
              Forget token
            </Btn>
          </SettingsSection>
        ) : null}

        <SettingsSection
          title="Operations"
          description="Operator tools for the Go workflow engine, which needs Postgres."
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
