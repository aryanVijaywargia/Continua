import { useId, useState, type ReactNode } from 'react';
import { Link, Navigate, useLocation } from 'react-router-dom';
import { clearApiKey, getApiKey, setApiKey } from '../api/client';
import { useTheme } from '../hooks/useTheme';
import { useRuntimeAuth } from '../auth/runtime';
import { PageHeader } from '../components/ui/PageHeader';
import {
  buildProjectOnlySearch,
  getProjectIdFromSearchParams,
} from '../utils/projectSearchParams';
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
  const [localApiKeyDraft, setLocalApiKeyDraft] = useState(() => getApiKey() ?? '');
  const [localApiKeySaved, setLocalApiKeySaved] = useState(() => Boolean(getApiKey()));
  const projectId = getProjectIdFromSearchParams(new URLSearchParams(location.search));

  if (runtimeAuth.public_demo_enabled) {
    return <Navigate to="/dashboard" replace />;
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        description="Local self-host access uses a project API key. Theme controls stay here."
        title="Settings"
      />

      <div className="flex max-w-[980px] flex-col px-5 pb-8 pt-2">
        <section className="max-w-xl py-[22px]">
          <LocalApiKeySettings
            draft={localApiKeyDraft}
            saved={localApiKeySaved}
            onDraftChange={setLocalApiKeyDraft}
            onSave={() => {
              const normalizedKey = localApiKeyDraft.trim();
              if (!normalizedKey) {
                return;
              }
              setApiKey(normalizedKey);
              setLocalApiKeyDraft(normalizedKey);
              setLocalApiKeySaved(true);
            }}
            onClear={() => {
              clearApiKey();
              setLocalApiKeyDraft('');
              setLocalApiKeySaved(false);
            }}
          />
        </section>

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

function SettingsSection({
  title,
  description,
  children,
}: {
  title: string;
  description: string;
  children: ReactNode;
}) {
  const headingId = useId();

  return (
    <section
      aria-labelledby={headingId}
      className="flex flex-wrap gap-x-10 gap-y-3 border-t border-line-strong py-[22px] first:border-t-0"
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

function LocalApiKeySettings({
  draft,
  saved,
  onDraftChange,
  onSave,
  onClear,
}: {
  draft: string;
  saved: boolean;
  onDraftChange: (value: string) => void;
  onSave: () => void;
  onClear: () => void;
}) {
  return (
    <>
      <div className="mb-4">
        <h2 className="text-xl font-black tight-headline text-[var(--continua-text-primary)]">
          Local API key
        </h2>
        <p className="mt-1 text-sm text-[var(--continua-text-secondary)]">
          Store a project API key in this browser for local self-hosted debugging.
        </p>
      </div>

      <div className="app-surface-muted p-4">
        <div className="text-xs font-semibold uppercase tracking-[0.16em] text-[var(--continua-text-muted)]">
          Current key
        </div>
        <div className="mt-2 text-sm text-[var(--continua-text-primary)]">
          {saved ? 'Saved in this browser' : 'No key saved'}
        </div>
      </div>

      <div className="mt-5">
        <label
          htmlFor="settings-local-api-key"
          className="mb-2 block text-sm font-semibold text-[var(--continua-text-primary)]"
        >
          Project API key
        </label>
        <input
          id="settings-local-api-key"
          className="app-input w-full"
          type="password"
          autoComplete="off"
          value={draft}
          onChange={(event) => onDraftChange(event.target.value)}
          placeholder="pk_..."
        />
      </div>

      <div className="mt-5 flex flex-col gap-3 sm:flex-row">
        <button
          type="button"
          className="app-button-primary"
          onClick={onSave}
          disabled={draft.trim() === ''}
        >
          Save local key
        </button>
        <button
          type="button"
          className="app-button-secondary"
          onClick={onClear}
          disabled={!saved}
        >
          Clear local key
        </button>
      </div>
    </>
  );
}
