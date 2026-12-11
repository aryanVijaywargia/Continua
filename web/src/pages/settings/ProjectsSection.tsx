import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Pencil, RotateCw, Trash2 } from 'lucide-react';
import { useLocation, useNavigate } from 'react-router-dom';
import {
  clearApiKey,
  createProject,
  deleteProject,
  forgetProjectApiKey,
  getFallbackProjectApiKey,
  getApiKey,
  getKnownProjectApiKey,
  isAuthError,
  renameProject,
  rememberProjectApiKey,
  rotateProjectApiKey,
  setApiKey,
  type Project,
  type ProjectWithKey,
} from '../../api/client';
import { useRuntimeAuth } from '../../auth/runtime';
import { CopyButton } from '../../components/CopyButton';
import { Btn } from '../../components/DebuggerKit';
import { DateTime } from '../../components/ui/DateTime';
import { Dialog } from '../../components/ui/Dialog';
import { maskApiKey } from '../../utils/apiKey';
import {
  buildProjectPath,
  getProjectIdFromSearchParams,
} from '../../utils/projectSearchParams';
import { queryErrorMessage } from '../traceDetail/queryError';
import { projectsQuery } from './projectsQuery';
import { TextField } from './TextField';

const HEAD_CELL =
  'border-b border-line-strong px-2.5 py-[7px] text-left text-[11px] font-medium text-fg-3 first:pl-0';
const CELL = 'overflow-hidden border-b border-line px-2.5 py-[9px] align-middle first:pl-0';
const ICON_BUTTON =
  'inline-flex h-7 w-7 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg';

/**
 * The Projects section of Settings: the project table, the create form, and
 * the rename, rotate-key, delete, and new-key dialogs.
 */
export function ProjectsSection() {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const location = useLocation();
  const localMode = useRuntimeAuth().local_mode_enabled === true;
  const { data, isLoading, isError, error, refetch } = useQuery(projectsQuery);

  const [renameTarget, setRenameTarget] = useState<Project | null>(null);
  const [rotateTarget, setRotateTarget] = useState<Project | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Project | null>(null);
  const [revealedKey, setRevealedKey] = useState<ProjectWithKey | null>(null);
  const [postRevealPath, setPostRevealPath] = useState<string | null>(null);
  const [activateRevealedKey, setActivateRevealedKey] = useState(false);

  const currentProjectId =
    getProjectIdFromSearchParams(new URLSearchParams(location.search)) ??
    data?.authenticated_project_id;

  const invalidateProjects = () => {
    queryClient.invalidateQueries({ queryKey: projectsQuery.queryKey });
  };

  const switchProject = (projectId: string) => {
    const nextParams = new URLSearchParams(location.search);
    nextParams.set('project_id', projectId);
    navigate({
      pathname: location.pathname,
      search: `?${nextParams.toString()}`,
      hash: location.hash,
    });
  };

  useEffect(() => {
    const authenticatedProjectId = data?.authenticated_project_id;
    const currentLocalKey = getApiKey();
    if (!authenticatedProjectId || !currentLocalKey) {
      return;
    }
    rememberProjectApiKey(authenticatedProjectId, currentLocalKey);
  }, [data?.authenticated_project_id]);

  return (
    <div className="flex flex-col gap-3.5">
      {isLoading ? (
        <p className="m-0 text-[13px] text-fg-2">Loading projects…</p>
      ) : isError ? (
        <ErrorPanel
          error={error}
          onRetry={() => {
            refetch();
          }}
        />
      ) : data && data.projects.length > 0 ? (
        <ProjectsTable
          currentProjectId={currentProjectId}
          localMode={localMode}
          projects={data.projects}
          onRename={setRenameTarget}
          onRotate={setRotateTarget}
          onDelete={setDeleteTarget}
          onSwitch={switchProject}
        />
      ) : !getApiKey() ? (
        <FirstRunHero />
      ) : (
        <p className="m-0 text-[13px] text-fg-2">
          No projects yet. Create one to get an API key for your SDK.
        </p>
      )}

      <CreateProjectForm
        onCreated={(project) => {
          const isFirstProject = !getApiKey() && (data?.projects.length ?? 0) === 0;
          if (isFirstProject) {
            setPostRevealPath(buildProjectPath('/dashboard', project.id));
          } else {
            invalidateProjects();
          }
          setRevealedKey(project);
        }}
      />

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

      {rotateTarget ? (
        <RotateKeyDialog
          project={rotateTarget}
          onClose={() => setRotateTarget(null)}
          onRotated={(project) => {
            setRotateTarget(null);
            setActivateRevealedKey(true);
            setRevealedKey(project);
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
              deleteTarget.id === data?.authenticated_project_id ||
              (deletedProjectKey !== null && deletedProjectKey === getApiKey());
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

      {revealedKey ? (
        <RevealKeyDialog
          project={revealedKey}
          onClose={() => {
            const nextPath = postRevealPath;
            const revealedProject = revealedKey;
            const shouldActivateRevealedKey = activateRevealedKey;
            setRevealedKey(null);
            setPostRevealPath(null);
            setActivateRevealedKey(false);
            rememberProjectApiKey(revealedProject.id, revealedProject.api_key);
            if (shouldActivateRevealedKey || !getApiKey()) {
              setApiKey(revealedProject.api_key);
            }
            invalidateProjects();
            if (nextPath) {
              navigate(nextPath, { replace: true });
            }
          }}
        />
      ) : null}
    </div>
  );
}

function ProjectsTable({
  currentProjectId,
  localMode,
  projects,
  onRename,
  onRotate,
  onDelete,
  onSwitch,
}: {
  currentProjectId?: string;
  localMode: boolean;
  projects: Project[];
  onRename: (project: Project) => void;
  onRotate: (project: Project) => void;
  onDelete: (project: Project) => void;
  onSwitch: (projectId: string) => void;
}) {
  return (
    // `relative` keeps the absolutely positioned sr-only header inside the
    // scroller; without it the page itself scrolls sideways on phones.
    <div className="relative overflow-x-auto">
      <table className="w-full min-w-[600px] table-fixed border-separate border-spacing-0">
        <thead>
          <tr>
            <th scope="col" className={`${HEAD_CELL} w-[30%]`}>
              Project
            </th>
            <th scope="col" className={`${HEAD_CELL} w-[22%]`}>
              API key
            </th>
            <th scope="col" className={`${HEAD_CELL} w-[16%]`}>
              Created
            </th>
            <th scope="col" className={`${HEAD_CELL} w-[17%] text-right`}>
              Use
            </th>
            <th scope="col" className={`${HEAD_CELL} text-right`}>
              <span className="sr-only">Manage</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {projects.map((project) => {
            const isCurrent = project.id === currentProjectId;
            const knownKey = getKnownProjectApiKey(project.id);
            return (
              <tr
                key={project.id}
                data-testid={`project-row-${project.id}`}
                aria-current={isCurrent ? 'true' : undefined}
              >
                <th scope="row" className={`${CELL} text-left font-normal`}>
                  <span
                    title={project.name}
                    className={`block truncate font-mono text-xs text-fg ${
                      isCurrent ? '-mx-[5px] w-fit max-w-full rounded-sm bg-sel px-[5px] py-px font-medium' : ''
                    }`}
                  >
                    {project.name}
                  </span>
                </th>
                <td className={CELL}>
                  {knownKey ? (
                    <span
                      className="font-mono text-xs text-fg-2"
                      title="The key this browser holds. The server keeps only a hash."
                    >
                      {maskApiKey(knownKey)}
                    </span>
                  ) : (
                    <span className="text-xs text-fg-3">Not in this browser</span>
                  )}
                </td>
                <td className={CELL}>
                  <DateTime
                    relative
                    className="font-mono text-xs text-fg-2"
                    value={project.created_at}
                  />
                </td>
                <td className={`${CELL} text-right`}>
                  {isCurrent ? (
                    <span className="text-xs text-fg-3">Current project</span>
                  ) : localMode || knownKey ? (
                    <button
                      type="button"
                      className="rounded-[3px] border border-line-strong px-2.5 py-[3px] text-xs text-fg hover:bg-hover"
                      onClick={() => onSwitch(project.id)}
                    >
                      Switch
                    </button>
                  ) : (
                    <span
                      className="text-xs text-fg-3"
                      title="Save this project's API key under Access to switch to it."
                    >
                      Key needed
                    </span>
                  )}
                </td>
                <td className={`${CELL} text-right`}>
                  <div className="inline-flex gap-0.5">
                    <button
                      type="button"
                      aria-label="Rename"
                      title="Rename"
                      className={ICON_BUTTON}
                      onClick={() => onRename(project)}
                    >
                      <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      aria-label="Rotate key"
                      title="Rotate key"
                      className={ICON_BUTTON}
                      onClick={() => onRotate(project)}
                    >
                      <RotateCw aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      aria-label="Delete"
                      title="Delete"
                      className={`${ICON_BUTTON} hover:text-err`}
                      onClick={() => onDelete(project)}
                    >
                      <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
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

const QUICKSTART_DOCS_URL = 'https://www.continua.in/docs/guides/quickstart';

function FirstRunHero() {
  return (
    <div
      data-testid="projects-first-run-hero"
      className="rounded-[3px] border border-line bg-panel p-5"
    >
      <p className="m-0 text-[11px] font-medium uppercase tracking-[0.06em] text-fg-3">
        Welcome to Continua
      </p>
      <h3 className="m-0 mt-2 text-[15px] font-semibold text-fg">
        Create your first project to mint an API key
      </h3>
      <p className="m-0 mt-2 max-w-2xl text-[13px] leading-6 text-fg-2">
        Projects isolate trace data and own the API key your SDK uses to ingest
        runs. We'll show the new key exactly once after creation — copy it then
        and store it somewhere safe.
      </p>
      <a
        href={QUICKSTART_DOCS_URL}
        target="_blank"
        rel="noreferrer"
        className="mt-3 inline-block text-[13px] font-medium text-accent hover:underline"
      >
        Read the quickstart →
      </a>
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
  return (
    <div className="rounded-[3px] border border-line bg-panel p-4">
      <p className="m-0 text-[13px] text-fg">{queryErrorMessage(error)}</p>
      <Btn kind="secondary" type="button" className="mt-3" onClick={onRetry}>
        Retry
      </Btn>
    </div>
  );
}

function CreateProjectForm({
  onCreated,
}: {
  onCreated: (project: ProjectWithKey) => void;
}) {
  const [name, setName] = useState('');
  const mutation = useMutation({
    mutationFn: (n: string) => createProject(n),
    onSuccess: (project) => {
      setName('');
      onCreated(project);
    },
  });

  const trimmed = name.trim();
  const submitDisabled = trimmed === '' || mutation.isPending;

  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        if (submitDisabled) return;
        mutation.mutate(trimmed);
      }}
    >
      <div className="flex flex-wrap items-end gap-2">
        <TextField
          label="New project name"
          placeholder="e.g. chatbot-v2"
          maxLength={100}
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
        <Btn kind="primary" type="submit" disabled={submitDisabled}>
          {mutation.isPending ? 'Creating…' : 'Create project'}
        </Btn>
      </div>
      <MutationError error={mutation.error} />
    </form>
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
    <Dialog title={`Rename "${project.name}"`} onClose={onClose}>
      <form
        onSubmit={(event) => {
          event.preventDefault();
          if (submitDisabled) return;
          mutation.mutate(trimmed);
        }}
      >
        <TextField
          label="New name"
          autoFocus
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
    </Dialog>
  );
}

function RotateKeyDialog({
  project,
  onClose,
  onRotated,
}: {
  project: Project;
  onClose: () => void;
  onRotated: (project: ProjectWithKey) => void;
}) {
  const mutation = useMutation({
    mutationFn: () => rotateProjectApiKey(project.id),
    onSuccess: onRotated,
  });

  return (
    <Dialog title={`Rotate key for "${project.name}"`} onClose={onClose}>
      <p className="m-0 text-[13px] leading-6 text-fg-2">
        A new API key will be generated. The current key stops working immediately,
        and the new key will be shown to you exactly once.
      </p>

      <MutationError error={mutation.error} />

      <DialogActions
        onClose={onClose}
        submitLabel={mutation.isPending ? 'Rotating…' : 'Rotate key'}
        submitDisabled={mutation.isPending}
        onSubmit={() => mutation.mutate()}
      />
    </Dialog>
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
    <Dialog title={`Delete "${project.name}"`} onClose={onClose}>
      <p className="m-0 mb-4 text-[13px] leading-6 text-fg-2">
        This permanently deletes the project and all its traces, sessions, spans,
        and payloads. This cannot be undone.
      </p>
      <TextField
        label="Type the project name to confirm"
        autoFocus
        value={confirm}
        onChange={(event) => setConfirm(event.target.value)}
        placeholder={project.name}
      />

      <MutationError error={mutation.error} />

      <DialogActions
        onClose={onClose}
        submitLabel={mutation.isPending ? 'Deleting…' : 'Delete project'}
        submitDisabled={!canSubmit}
        submitKind="danger"
        onSubmit={() => mutation.mutate()}
      />
    </Dialog>
  );
}

function RevealKeyDialog({
  project,
  onClose,
}: {
  project: ProjectWithKey;
  onClose: () => void;
}) {
  return (
    <Dialog title={`API key for "${project.name}"`} onClose={onClose}>
      <p className="m-0 rounded-[3px] border border-warn-line bg-warn-bg p-3 text-[13px] text-fg">
        Copy this key now. It will not be shown again. If you lose it, rotate the key
        to issue a new one.
      </p>

      <div className="mt-4">
        <div className="mb-1.5 text-xs text-fg-2">API key</div>
        <div className="flex items-center gap-2">
          <code
            data-testid="revealed-api-key"
            className="flex-1 break-all rounded-[3px] border border-line bg-code px-3 py-2 font-mono text-xs text-fg"
          >
            {project.api_key}
          </code>
          <CopyButton value={project.api_key} idleLabel="Copy" />
        </div>
      </div>

      <div className="mt-4">
        <div className="mb-1.5 text-xs text-fg-2">Python SDK snippet</div>
        <pre className="m-0 overflow-x-auto rounded-[3px] border border-line bg-code p-3 font-mono text-xs text-fg">
{`from continua import Continua

Continua.init(
    api_key="${project.api_key}",
    endpoint="${window.location.origin}",
)`}
        </pre>
      </div>

      <DialogActions onClose={onClose} closeLabel="Done" />
    </Dialog>
  );
}

function DialogActions({
  onClose,
  closeLabel = 'Cancel',
  submitLabel,
  submitDisabled,
  submitKind = 'primary',
  onSubmit,
}: {
  onClose: () => void;
  closeLabel?: string;
  submitLabel?: string;
  submitDisabled?: boolean;
  submitKind?: 'primary' | 'danger';
  onSubmit?: () => void;
}) {
  return (
    <div className="mt-5 flex justify-end gap-2">
      <Btn kind="secondary" type="button" onClick={onClose}>
        {closeLabel}
      </Btn>
      {submitLabel ? (
        <Btn
          kind={submitKind}
          type={onSubmit ? 'button' : 'submit'}
          disabled={submitDisabled}
          onClick={onSubmit}
        >
          {submitLabel}
        </Btn>
      ) : null}
    </div>
  );
}

function MutationError({ error }: { error: unknown }) {
  if (!error) return null;
  return (
    <p
      role="alert"
      className="m-0 mt-3 rounded-[3px] border border-err-line bg-err-bg px-3 py-2 text-[13px] text-fg"
    >
      {queryErrorMessage(error)}
    </p>
  );
}
