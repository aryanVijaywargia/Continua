import { useEffect, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useNavigate } from 'react-router-dom';
import {
  ApiError,
  clearApiKey,
  createProject,
  deleteProject,
  fetchProjects,
  forgetProjectApiKey,
  getFallbackProjectApiKey,
  getApiKey,
  getKnownProjectApiKey,
  isAuthError,
  renameProject,
  setApiKey,
  type Project,
} from '../api/client';
import { PageHeader } from '../components/ui/PageHeader';
import { buildProjectPath } from '../utils/projectSearchParams';

const PROJECTS_QUERY_KEY = ['projects'] as const;

export function ProjectsPage() {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { data, isLoading, isError, error, refetch } = useQuery({
    queryKey: PROJECTS_QUERY_KEY,
    queryFn: fetchProjects,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [renameTarget, setRenameTarget] = useState<Project | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Project | null>(null);

  const invalidateProjects = () => {
    queryClient.invalidateQueries({ queryKey: PROJECTS_QUERY_KEY });
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        title="Projects"
        description="Create and manage projects used to isolate trace data. An SDK names its project in the X-Continua-Project header."
        actions={
          <button
            type="button"
            className="app-button-primary"
            onClick={() => setCreateOpen(true)}
          >
            Create project
          </button>
        }
      />

      <div className="max-w-5xl p-6">
        {isLoading ? (
          <p className="text-sm text-[var(--c-text-secondary)]">Loading projects…</p>
        ) : isError ? (
          <ErrorPanel
            error={error}
            onRetry={() => {
              refetch();
            }}
          />
        ) : data && data.projects.length > 0 ? (
          <ProjectsTable
            projects={data.projects}
            onRename={setRenameTarget}
            onDelete={setDeleteTarget}
          />
        ) : !getApiKey() ? (
          <FirstRunHero onCreate={() => setCreateOpen(true)} />
        ) : (
          <EmptyState onCreate={() => setCreateOpen(true)} />
        )}
      </div>

      {createOpen ? (
        <CreateProjectDialog
          onClose={() => setCreateOpen(false)}
          onCreated={(project) => {
            const isFirstProject = (data?.projects.length ?? 0) === 0;
            invalidateProjects();
            setCreateOpen(false);
            if (isFirstProject) {
              navigate(buildProjectPath('/dashboard', project.id), { replace: true });
            }
          }}
        />
      ) : null}

      {renameTarget ? (
        <RenameProjectDialog
          project={renameTarget}
          onClose={() => setRenameTarget(null)}
          onRenamed={() => {
            invalidateProjects();
            setRenameTarget(null);
          }}
        />
      ) : null}

      {deleteTarget ? (
        <DeleteProjectDialog
          project={deleteTarget}
          onClose={() => setDeleteTarget(null)}
          onDeleted={() => {
            const deletedProjectKey = getKnownProjectApiKey(deleteTarget.id);
            const deletedCurrentLocalKey =
              deletedProjectKey !== null && deletedProjectKey === getApiKey();
            forgetProjectApiKey(deleteTarget.id);
            if (deletedCurrentLocalKey) {
              const fallbackKey = getFallbackProjectApiKey();
              if (fallbackKey) {
                setApiKey(fallbackKey);
              } else {
                clearApiKey();
              }
            }
            invalidateProjects();
            setDeleteTarget(null);
          }}
        />
      ) : null}

    </div>
  );
}

function ProjectsTable({
  projects,
  onRename,
  onDelete,
}: {
  projects: Project[];
  onRename: (project: Project) => void;
  onDelete: (project: Project) => void;
}) {
  return (
    <div className="overflow-hidden rounded-md border border-[var(--c-border)] bg-[var(--c-surface)]">
      <table className="min-w-full divide-y divide-[var(--c-border)]">
        <thead className="bg-[var(--c-app-bg)]">
          <tr>
            <th className="px-4 py-2 text-left text-xs font-semibold uppercase tracking-wide text-[var(--c-text-muted)]">
              Name
            </th>
            <th className="px-4 py-2 text-left text-xs font-semibold uppercase tracking-wide text-[var(--c-text-muted)]">
              Project ID
            </th>
            <th className="px-4 py-2 text-left text-xs font-semibold uppercase tracking-wide text-[var(--c-text-muted)]">
              Created
            </th>
            <th className="px-4 py-2 text-right text-xs font-semibold uppercase tracking-wide text-[var(--c-text-muted)]">
              Actions
            </th>
          </tr>
        </thead>
        <tbody className="divide-y divide-[var(--c-border)]">
          {projects.map((project) => {
            return (
              <tr key={project.id} data-testid={`project-row-${project.id}`}>
                <td className="px-4 py-3 text-sm font-medium text-[var(--c-text-primary)]">
                  {project.name}
                </td>
                <td className="px-4 py-3 font-mono text-xs text-[var(--c-text-secondary)]">
                  {project.id}
                </td>
                <td className="px-4 py-3 text-sm text-[var(--c-text-secondary)]">
                  {new Date(project.created_at).toLocaleString()}
                </td>
                <td className="px-4 py-3 text-right">
                  <div className="inline-flex flex-wrap justify-end gap-2">
                    <button
                      type="button"
                      className="app-button-secondary"
                      onClick={() => onRename(project)}
                    >
                      Rename
                    </button>
                    <button
                      type="button"
                      className="app-button-secondary"
                      onClick={() => onDelete(project)}
                    >
                      Delete
                    </button>
                  </div>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function EmptyState({ onCreate }: { onCreate: () => void }) {
  return (
    <div className="app-surface-muted p-8 text-center">
      <p className="text-sm text-[var(--c-text-secondary)]">
        No projects yet. Create one to isolate trace data.
      </p>
      <button type="button" className="app-button-primary mt-4" onClick={onCreate}>
        Create project
      </button>
    </div>
  );
}

const QUICKSTART_DOCS_URL = 'https://www.continua.in/docs/guides/quickstart';

function FirstRunHero({ onCreate }: { onCreate: () => void }) {
  return (
    <div
      data-testid="projects-first-run-hero"
      className="app-surface-muted p-10"
    >
      <p className="text-[11px] font-semibold uppercase tracking-[0.12em] text-[var(--c-text-muted)]">
        Welcome to Continua
      </p>
      <h2 className="mt-3 text-xl font-semibold text-[var(--c-text-primary)]">
        Create your first project
      </h2>
      <p className="mt-3 max-w-2xl text-sm leading-6 text-[var(--c-text-secondary)]">
        Projects isolate trace data. An SDK sends its project name in the
        X-Continua-Project header, and a new name creates the project.
      </p>
      <div className="mt-6 flex flex-wrap items-center gap-3">
        <button type="button" className="app-button-primary" onClick={onCreate}>
          Create project
        </button>
        <a
          href={QUICKSTART_DOCS_URL}
          target="_blank"
          rel="noreferrer"
          className="text-sm font-medium text-[var(--c-accent-text)] hover:underline"
        >
          Read the quickstart →
        </a>
      </div>
    </div>
  );
}

function ErrorPanel({
  error,
  onRetry,
}: {
  error: unknown;
  onRetry: () => void;
}) {
  const message =
    error instanceof ApiError
      ? error.message
      : error instanceof Error
        ? error.message
        : 'Failed to load projects';

  return (
    <div className="rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] p-4">
      <p className="text-sm text-[var(--c-text-primary)]">{message}</p>
      <button type="button" className="app-button-secondary mt-3" onClick={onRetry}>
        Retry
      </button>
    </div>
  );
}

function CreateProjectDialog({
  onClose,
  onCreated,
}: {
  onClose: () => void;
  onCreated: (project: Project) => void;
}) {
  const [name, setName] = useState('');
  const mutation = useMutation({
    mutationFn: (n: string) => createProject(n),
    onSuccess: onCreated,
  });

  const trimmed = name.trim();
  const submitDisabled = trimmed === '' || mutation.isPending;

  return (
    <DialogShell title="Create project" onClose={onClose}>
      <form
        onSubmit={(event) => {
          event.preventDefault();
          if (submitDisabled) return;
          mutation.mutate(trimmed);
        }}
      >
        <label
          htmlFor="create-project-name"
          className="mb-2 block text-sm font-semibold text-[var(--c-text-primary)]"
        >
          Project name
        </label>
        <input
          id="create-project-name"
          autoFocus
          className="app-input w-full"
          placeholder="e.g. chatbot-v2"
          maxLength={100}
          value={name}
          onChange={(event) => setName(event.target.value)}
        />

        <MutationError error={mutation.error} />

        <DialogActions
          onClose={onClose}
          submitLabel={mutation.isPending ? 'Creating…' : 'Create project'}
          submitDisabled={submitDisabled}
        />
      </form>
    </DialogShell>
  );
}

function RenameProjectDialog({
  project,
  onClose,
  onRenamed,
}: {
  project: Project;
  onClose: () => void;
  onRenamed: (project: Project) => void;
}) {
  const [name, setName] = useState(project.name);
  const mutation = useMutation({
    mutationFn: (n: string) => renameProject(project.id, n),
    onSuccess: onRenamed,
  });

  const trimmed = name.trim();
  const submitDisabled =
    trimmed === '' || trimmed === project.name || mutation.isPending;

  return (
    <DialogShell title={`Rename "${project.name}"`} onClose={onClose}>
      <form
        onSubmit={(event) => {
          event.preventDefault();
          if (submitDisabled) return;
          mutation.mutate(trimmed);
        }}
      >
        <label
          htmlFor="rename-project-name"
          className="mb-2 block text-sm font-semibold text-[var(--c-text-primary)]"
        >
          New name
        </label>
        <input
          id="rename-project-name"
          autoFocus
          className="app-input w-full"
          maxLength={100}
          value={name}
          onChange={(event) => setName(event.target.value)}
        />

        <MutationError error={mutation.error} />

        <DialogActions
          onClose={onClose}
          submitLabel={mutation.isPending ? 'Saving…' : 'Save'}
          submitDisabled={submitDisabled}
        />
      </form>
    </DialogShell>
  );
}

function DeleteProjectDialog({
  project,
  onClose,
  onDeleted,
}: {
  project: Project;
  onClose: () => void;
  onDeleted: () => void;
}) {
  const [confirm, setConfirm] = useState('');
  const [retriedWithFallback, setRetriedWithFallback] = useState(false);
  const mutation = useMutation({
    mutationFn: () => deleteProject(project.id),
    onSuccess: onDeleted,
  });

  useEffect(() => {
    if (retriedWithFallback || !isAuthError(mutation.error)) {
      return;
    }

    const fallbackKey = getFallbackProjectApiKey(getApiKey());
    if (!fallbackKey) {
      return;
    }

    setRetriedWithFallback(true);
    setApiKey(fallbackKey);
    mutation.reset();
    mutation.mutate();
  }, [mutation, mutation.error, mutation.mutate, mutation.reset, retriedWithFallback]);

  const canSubmit = confirm === project.name && !mutation.isPending;

  return (
    <DialogShell title={`Delete "${project.name}"`} onClose={onClose}>
      <p className="text-sm text-[var(--c-text-secondary)]">
        This permanently deletes the project and all its traces, sessions, spans,
        and payloads. This cannot be undone.
      </p>
      <label
        htmlFor="delete-project-confirm"
        className="mt-4 mb-2 block text-sm font-semibold text-[var(--c-text-primary)]"
      >
        Type the project name to confirm
      </label>
      <input
        id="delete-project-confirm"
        autoFocus
        className="app-input w-full"
        value={confirm}
        onChange={(event) => setConfirm(event.target.value)}
        placeholder={project.name}
      />

      <MutationError error={mutation.error} />

      <DialogActions
        onClose={onClose}
        submitLabel={mutation.isPending ? 'Deleting…' : 'Delete project'}
        submitDisabled={!canSubmit}
        submitTone="danger"
        onSubmit={() => mutation.mutate()}
      />
    </DialogShell>
  );
}

function DialogShell({
  title,
  onClose,
  children,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 px-4 backdrop-blur-sm">
      <button
        type="button"
        aria-label={`Close ${title} dialog`}
        className="absolute inset-0"
        onClick={onClose}
      />
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className="relative z-10 w-full max-w-xl rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] p-5 shadow-xl"
      >
        <h3 className="mb-4 text-lg font-semibold text-[var(--c-text-primary)]">
          {title}
        </h3>
        {children}
      </div>
    </div>
  );
}

function DialogActions({
  onClose,
  submitLabel,
  submitDisabled,
  submitTone = 'primary',
  onSubmit,
}: {
  onClose: () => void;
  submitLabel?: string;
  submitDisabled?: boolean;
  submitTone?: 'primary' | 'danger';
  onSubmit?: () => void;
}) {
  return (
    <div className="mt-5 flex justify-end gap-2">
      <button type="button" className="app-button-secondary" onClick={onClose}>
        Cancel
      </button>
      {submitLabel ? (
        <button
          type={onSubmit ? 'button' : 'submit'}
          className={
            submitTone === 'danger' ? 'app-button-primary' : 'app-button-primary'
          }
          disabled={submitDisabled}
          onClick={onSubmit}
          data-tone={submitTone}
        >
          {submitLabel}
        </button>
      ) : null}
    </div>
  );
}

function MutationError({ error }: { error: unknown }) {
  if (!error) return null;
  const message =
    error instanceof ApiError
      ? error.message
      : error instanceof Error
        ? error.message
        : 'Request failed';
  return (
    <p
      role="alert"
      className="mt-3 rounded-md border border-[var(--c-red-border)] bg-[var(--c-red-faint)] px-3 py-2 text-sm text-[var(--c-text-primary)]"
    >
      {message}
    </p>
  );
}
