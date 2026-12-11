import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { RouterProvider, createMemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  clearApiKey,
  rememberProjectApiKey,
  setApiKey,
} from '../../api/client';
import { RuntimeAuthStateProvider, type RuntimeAuthState } from '../../auth/runtime';
import { jsonResponse, mockClipboard, type RequestInput } from '../testUtils';
import { ProjectsSection } from './ProjectsSection';

const EXISTING_PROJECT = {
  id: '00000000-0000-0000-0000-000000000001',
  name: 'Existing Project',
  created_at: '2026-05-01T00:00:00.000Z',
  updated_at: '2026-05-01T00:00:00.000Z',
};

function renderProjectsPage({
  auth = { status: 'ready' },
  initialEntry = '/settings',
}: { auth?: RuntimeAuthState; initialEntry?: string } = {}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  const router = createMemoryRouter(
    [
      { path: '/settings', element: <ProjectsSection /> },
      { path: '/dashboard', element: <div>Dashboard</div> },
    ],
    { initialEntries: [initialEntry] }
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RuntimeAuthStateProvider auth={auth}>
        <RouterProvider router={router} />
      </RuntimeAuthStateProvider>
    </QueryClientProvider>
  );
  return router;
}

async function createProjectInline(
  user: ReturnType<typeof userEvent.setup>,
  name: string
): Promise<void> {
  await user.type(screen.getByLabelText('New project name'), name);
  await user.click(screen.getByRole('button', { name: 'Create project' }));
}

beforeEach(() => {
  window.localStorage.clear();
  setApiKey('test-key');
});

afterEach(() => {
  clearApiKey();
  vi.restoreAllMocks();
});

describe('ProjectsSection', () => {
  it('lists projects from the API', async () => {
    const fetchMock = vi.fn(async (input: RequestInput) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects')) {
        return jsonResponse({
          projects: [
            EXISTING_PROJECT,
            {
              id: 'other-id',
              name: 'chatbot',
              created_at: '2026-05-02T00:00:00.000Z',
              updated_at: '2026-05-02T00:00:00.000Z',
            },
          ],
        });
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    expect(await screen.findByText('Existing Project')).toBeInTheDocument();
    expect(screen.getByText('chatbot')).toBeInTheDocument();
  });

  it('creates a project and reveals the api_key once', async () => {
    const user = userEvent.setup();
    mockClipboard();

    let listCalls = 0;
    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects') && (!init?.method || init.method === 'GET')) {
        listCalls += 1;
        if (listCalls === 1) {
          return jsonResponse({ projects: [EXISTING_PROJECT] });
        }
        return jsonResponse({
          projects: [
            EXISTING_PROJECT,
            {
              id: 'new-id',
              name: 'new-bot',
              created_at: '2026-05-03T00:00:00.000Z',
              updated_at: '2026-05-03T00:00:00.000Z',
            },
          ],
        });
      }
      if (url.includes('/api/projects') && init?.method === 'POST') {
        return jsonResponse(
          {
            id: 'new-id',
            name: 'new-bot',
            created_at: '2026-05-03T00:00:00.000Z',
            updated_at: '2026-05-03T00:00:00.000Z',
            api_key: 'pk_revealedkey123',
          },
          201
        );
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await screen.findByText('Existing Project');

    await createProjectInline(user, 'new-bot');

    expect(await screen.findByTestId('revealed-api-key')).toHaveTextContent(
      'pk_revealedkey123'
    );
  });

  it('stores the first project key for local first-run onboarding', async () => {
    const user = userEvent.setup();
    mockClipboard();
    clearApiKey();

    let listCalls = 0;
    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects') && (!init?.method || init.method === 'GET')) {
        listCalls += 1;
        if (listCalls === 1) {
          return jsonResponse({ projects: [] });
        }
        return jsonResponse({
          projects: [
            {
              id: 'first-id',
              name: 'first-project',
              created_at: '2026-05-03T00:00:00.000Z',
              updated_at: '2026-05-03T00:00:00.000Z',
            },
          ],
        });
      }
      if (url.includes('/api/projects') && init?.method === 'POST') {
        return jsonResponse(
          {
            id: 'first-id',
            name: 'first-project',
            created_at: '2026-05-03T00:00:00.000Z',
            updated_at: '2026-05-03T00:00:00.000Z',
            api_key: 'pk_first_project_key',
          },
          201
        );
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    const router = renderProjectsPage();

    expect(await screen.findByTestId('projects-first-run-hero')).toBeInTheDocument();
    await createProjectInline(user, 'first-project');

    expect(await screen.findByTestId('revealed-api-key')).toHaveTextContent(
      'pk_first_project_key'
    );
    expect(window.localStorage.getItem('continua_api_key')).toBeNull();

    const revealDialog = screen.getByRole('dialog', { name: /api key for/i });
    await user.click(within(revealDialog).getByRole('button', { name: /done/i }));

    expect(window.localStorage.getItem('continua_api_key')).toBe(
      'pk_first_project_key'
    );
    expect(router.state.location.pathname).toBe('/dashboard');
    expect(router.state.location.search).toBe('?project_id=first-id');
  });

  it('shows the first-run welcome hero when no key and no projects exist', async () => {
    clearApiKey();
    const fetchMock = vi.fn(async (input: RequestInput) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects')) {
        return jsonResponse({ projects: [] });
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    expect(await screen.findByTestId('projects-first-run-hero')).toBeInTheDocument();
    expect(
      screen.getByText(/create your first project to mint an api key/i)
    ).toBeInTheDocument();
    expect(screen.queryByText(/no projects yet/i)).toBeNull();
  });

  it('falls back to the terse empty state when a key exists but projects are empty', async () => {
    setApiKey('pk_returning_operator');
    const fetchMock = vi.fn(async (input: RequestInput) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects')) {
        return jsonResponse({ projects: [] });
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    expect(await screen.findByText(/no projects yet/i)).toBeInTheDocument();
    expect(screen.queryByTestId('projects-first-run-hero')).toBeNull();
  });

  it('renames a project via the rename dialog', async () => {
    const user = userEvent.setup();

    const target = {
      id: 'rename-id',
      name: 'old-name',
      created_at: '2026-05-04T00:00:00.000Z',
      updated_at: '2026-05-04T00:00:00.000Z',
    };

    let listCalls = 0;
    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects') && (!init?.method || init.method === 'GET')) {
        listCalls += 1;
        if (listCalls === 1) {
          return jsonResponse({ projects: [EXISTING_PROJECT, target] });
        }
        return jsonResponse({
          projects: [EXISTING_PROJECT, { ...target, name: 'new-name' }],
        });
      }
      if (url.includes(`/api/projects/${target.id}`) && init?.method === 'PATCH') {
        return jsonResponse({ ...target, name: 'new-name' });
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await screen.findByText('old-name');
    const row = screen.getByTestId(`project-row-${target.id}`);
    await user.click(within(row).getByRole('button', { name: /rename/i }));

    const renameDialog = await screen.findByRole('dialog', { name: /rename "old-name"/i });
    const input = within(renameDialog).getByLabelText(/new name/i);
    await user.clear(input);
    await user.type(input, 'new-name');
    await user.click(within(renameDialog).getByRole('button', { name: /save/i }));

    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(await screen.findByText('new-name')).toBeInTheDocument();
  });

  it('deletes a project after typing its name to confirm', async () => {
    const user = userEvent.setup();

    const target = {
      id: 'delete-id',
      name: 'doomed-bot',
      created_at: '2026-05-05T00:00:00.000Z',
      updated_at: '2026-05-05T00:00:00.000Z',
    };

    let listCalls = 0;
    const deleteCalls: string[] = [];
    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects') && (!init?.method || init.method === 'GET')) {
        listCalls += 1;
        if (listCalls === 1) {
          return jsonResponse({ projects: [EXISTING_PROJECT, target] });
        }
        return jsonResponse({ projects: [EXISTING_PROJECT] });
      }
      if (url.includes(`/api/projects/${target.id}`) && init?.method === 'DELETE') {
        deleteCalls.push(url);
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await screen.findByText('doomed-bot');
    const row = screen.getByTestId(`project-row-${target.id}`);
    await user.click(within(row).getByRole('button', { name: /delete/i }));

    const deleteDialog = await screen.findByRole('dialog', { name: /delete "doomed-bot"/i });
    const confirmBtn = within(deleteDialog).getByRole('button', { name: /delete project/i });
    expect(confirmBtn).toBeDisabled();

    await user.type(within(deleteDialog).getByLabelText(/type the project name/i), 'doomed-bot');
    expect(confirmBtn).toBeEnabled();
    await user.click(confirmBtn);

    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(deleteCalls.length).toBe(1);
    await waitFor(() => {
      expect(screen.queryByText('doomed-bot')).toBeNull();
    });
  });

  it('switches to another known local key after deleting the current-key project', async () => {
    const user = userEvent.setup();
    const currentKeyProject = {
      id: 'same-name-a',
      name: 'same-name',
      created_at: '2026-05-05T00:00:00.000Z',
      updated_at: '2026-05-05T00:00:00.000Z',
    };
    const fallbackProject = {
      id: 'same-name-b',
      name: 'same-name',
      created_at: '2026-05-06T00:00:00.000Z',
      updated_at: '2026-05-06T00:00:00.000Z',
    };

    setApiKey('pk_current_project');
    rememberProjectApiKey(fallbackProject.id, 'pk_fallback_project');

    let listCalls = 0;
    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects') && (!init?.method || init.method === 'GET')) {
        listCalls += 1;
        return jsonResponse({
          authenticated_project_id: currentKeyProject.id,
          projects:
            listCalls === 1
              ? [currentKeyProject, fallbackProject]
              : [fallbackProject],
        });
      }
      if (
        url.includes(`/api/projects/${currentKeyProject.id}`) &&
        init?.method === 'DELETE'
      ) {
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await screen.findAllByText('same-name');
    const row = screen.getByTestId(`project-row-${currentKeyProject.id}`);
    await user.click(within(row).getByRole('button', { name: /delete/i }));
    const deleteDialog = await screen.findByRole('dialog', { name: /delete "same-name"/i });
    await user.type(
      within(deleteDialog).getByLabelText(/type the project name/i),
      'same-name'
    );
    await user.click(within(deleteDialog).getByRole('button', { name: /delete project/i }));

    await waitFor(() => {
      expect(window.localStorage.getItem('continua_api_key')).toBe(
        'pk_fallback_project'
      );
    });
    expect(screen.getByTestId(`project-row-${fallbackProject.id}`)).toBeInTheDocument();
  });

  it('retries delete with a remembered fallback key after a stale-key 401', async () => {
    const user = userEvent.setup();
    const target = {
      id: 'stale-key-target',
      name: 'stale-key-target',
      created_at: '2026-05-05T00:00:00.000Z',
      updated_at: '2026-05-05T00:00:00.000Z',
    };
    const fallbackProject = {
      id: 'fallback-id',
      name: 'fallback-project',
      created_at: '2026-05-06T00:00:00.000Z',
      updated_at: '2026-05-06T00:00:00.000Z',
    };

    setApiKey('pk_stale_project');
    rememberProjectApiKey(fallbackProject.id, 'pk_fallback_project');

    let deleteCalls = 0;
    let listCalls = 0;
    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects') && (!init?.method || init.method === 'GET')) {
        listCalls += 1;
        return jsonResponse({
          projects:
            listCalls === 1
              ? [target, fallbackProject]
              : [fallbackProject],
        });
      }
      if (url.includes(`/api/projects/${target.id}`) && init?.method === 'DELETE') {
        deleteCalls += 1;
        if (deleteCalls === 1) {
          return jsonResponse(
            { code: 'invalid_api_key', message: 'Invalid API key' },
            401
          );
        }
        expect((init?.headers as Record<string, string>).Authorization).toBe(
          'Bearer pk_fallback_project'
        );
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    const row = await screen.findByTestId(`project-row-${target.id}`);
    await user.click(within(row).getByRole('button', { name: /delete/i }));
    const deleteDialog = await screen.findByRole('dialog', {
      name: /delete "stale-key-target"/i,
    });
    await user.type(
      within(deleteDialog).getByLabelText(/type the project name/i),
      target.name
    );
    await user.click(within(deleteDialog).getByRole('button', { name: /delete project/i }));

    await waitFor(() => {
      expect(deleteCalls).toBe(2);
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(window.localStorage.getItem('continua_api_key')).toBe(
      'pk_fallback_project'
    );
  });

  it('clears the revealed key when the reveal dialog is closed', async () => {
    const user = userEvent.setup();
    mockClipboard();

    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects') && (!init?.method || init.method === 'GET')) {
        return jsonResponse({ projects: [EXISTING_PROJECT] });
      }
      if (url.includes('/api/projects') && init?.method === 'POST') {
        return jsonResponse(
          {
            id: 'new-id',
            name: 'closer-bot',
            created_at: '2026-05-06T00:00:00.000Z',
            updated_at: '2026-05-06T00:00:00.000Z',
            api_key: 'pk_sensitive_value',
          },
          201
        );
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await screen.findByText('Existing Project');
    await createProjectInline(user, 'closer-bot');

    const reveal = await screen.findByTestId('revealed-api-key');
    expect(reveal).toHaveTextContent('pk_sensitive_value');

    const revealDialog = screen.getByRole('dialog', { name: /api key for/i });
    await user.click(within(revealDialog).getByRole('button', { name: /done/i }));

    await waitFor(() => {
      expect(screen.queryByTestId('revealed-api-key')).toBeNull();
    });
  });

  it('rotates the key and reveals the new plaintext value', async () => {
    const user = userEvent.setup();
    mockClipboard();

    const target = {
      id: 'rotate-id',
      name: 'rotate-bot',
      created_at: '2026-05-04T00:00:00.000Z',
      updated_at: '2026-05-04T00:00:00.000Z',
    };

    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.endsWith('/api/projects') || url.includes('/api/projects?')) {
        return jsonResponse({ projects: [EXISTING_PROJECT, target] });
      }
      if (url.includes('/rotate') && init?.method === 'POST') {
        return jsonResponse({
          ...target,
          api_key: 'pk_newkey789',
        });
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await screen.findByText('rotate-bot');
    const row = screen.getByTestId(`project-row-${target.id}`);
    await user.click(within(row).getByRole('button', { name: /rotate key/i }));

    const rotateDialog = await screen.findByRole('dialog', { name: /rotate key for/i });
    await user.click(within(rotateDialog).getByRole('button', { name: /^rotate key$/i }));

    expect(await screen.findByTestId('revealed-api-key')).toHaveTextContent(
      'pk_newkey789'
    );

    const revealDialog = screen.getByRole('dialog', { name: /api key for/i });
    await user.click(within(revealDialog).getByRole('button', { name: /done/i }));

    expect(window.localStorage.getItem('continua_api_key')).toBe('pk_newkey789');
  });

  it('explains a failed rotate as a missing project API key in local mode', async () => {
    const user = userEvent.setup();
    clearApiKey();

    const fetchMock = mockProjectListOnly();
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await openRotateDialogAndSubmit(user);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/project api key/i);
    expect(screen.queryByText(/sign in required/i)).toBeNull();
    expect(mutationRequests(fetchMock)).toEqual([]);
  });

  it('keeps rotate, rename, and delete protected when no project API key is available', async () => {
    const user = userEvent.setup();
    clearApiKey();

    const fetchMock = mockProjectListOnly();
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await openRotateDialogAndSubmit(user);
    const rotateDialog = screen.getByRole('dialog', { name: /rotate key for/i });
    expect(await within(rotateDialog).findByRole('alert')).toBeInTheDocument();
    expect(screen.queryByTestId('revealed-api-key')).toBeNull();
    await user.click(within(rotateDialog).getByRole('button', { name: /cancel/i }));

    const row = screen.getByTestId(`project-row-${EXISTING_PROJECT.id}`);
    await user.click(within(row).getByRole('button', { name: /^rename$/i }));
    const renameDialog = await screen.findByRole('dialog', { name: /rename/i });
    await user.clear(within(renameDialog).getByLabelText(/new name/i));
    await user.type(within(renameDialog).getByLabelText(/new name/i), 'Renamed');
    await user.click(within(renameDialog).getByRole('button', { name: /^save$/i }));
    expect(await within(renameDialog).findByRole('alert')).toBeInTheDocument();
    await user.click(within(renameDialog).getByRole('button', { name: /cancel/i }));

    await user.click(within(row).getByRole('button', { name: /^delete$/i }));
    const deleteDialog = await screen.findByRole('dialog', { name: /delete "/i });
    await user.type(
      within(deleteDialog).getByLabelText(/type the project name to confirm/i),
      EXISTING_PROJECT.name
    );
    await user.click(
      within(deleteDialog).getByRole('button', { name: /delete project/i })
    );
    expect(await within(deleteDialog).findByRole('alert')).toBeInTheDocument();

    expect(mutationRequests(fetchMock)).toEqual([]);
  });

  it('closes the new-key dialog on Escape and still keeps the key', async () => {
    const user = userEvent.setup();
    mockClipboard();
    clearApiKey();

    const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/projects') && (!init?.method || init.method === 'GET')) {
        return jsonResponse({ projects: [EXISTING_PROJECT] });
      }
      if (url.includes('/api/projects') && init?.method === 'POST') {
        return jsonResponse(
          {
            id: 'escape-id',
            name: 'escape-bot',
            created_at: '2026-05-06T00:00:00.000Z',
            updated_at: '2026-05-06T00:00:00.000Z',
            api_key: 'pk_escape_value',
          },
          201
        );
      }
      throw new Error(`unexpected ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    await screen.findByText('Existing Project');
    await createProjectInline(user, 'escape-bot');

    const revealDialog = await screen.findByRole('dialog', { name: 'API key for "escape-bot"' });
    expect(revealDialog).toHaveAttribute('aria-modal', 'true');
    expect(revealDialog).toContainElement(document.activeElement as HTMLElement);

    await user.keyboard('{Escape}');

    expect(screen.queryByRole('dialog')).toBeNull();
    expect(window.localStorage.getItem('continua_api_key')).toBe('pk_escape_value');
    expect(
      JSON.parse(window.localStorage.getItem('continua_project_api_keys') ?? '{}')
    ).toMatchObject({ 'escape-id': 'pk_escape_value' });
  });

  it('closes the row dialogs on Escape and returns focus to the row button', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('fetch', mockProjectListOnly());

    renderProjectsPage();

    const row = await screen.findByTestId(`project-row-${EXISTING_PROJECT.id}`);
    const renameButton = within(row).getByRole('button', { name: 'Rename' });
    await user.click(renameButton);

    const renameDialog = await screen.findByRole('dialog', { name: /rename/i });
    expect(within(renameDialog).getByLabelText('New name')).toHaveFocus();

    await user.keyboard('{Escape}');

    expect(screen.queryByRole('dialog')).toBeNull();
    expect(renameButton).toHaveFocus();
  });

  it('shows the masked key this browser holds for each project', async () => {
    const otherProject = {
      id: 'other-id',
      name: 'chatbot-v2',
      created_at: '2026-05-02T00:00:00.000Z',
      updated_at: '2026-05-02T00:00:00.000Z',
    };
    rememberProjectApiKey(EXISTING_PROJECT.id, `pk_${'a'.repeat(48)}4f2a`);
    const fetchMock = vi.fn(async () =>
      jsonResponse({ projects: [EXISTING_PROJECT, otherProject] })
    );
    vi.stubGlobal('fetch', fetchMock);

    renderProjectsPage();

    const knownRow = await screen.findByTestId(`project-row-${EXISTING_PROJECT.id}`);
    expect(within(knownRow).getByText('pk_…4f2a')).toBeInTheDocument();
    expect(knownRow).not.toHaveTextContent('a'.repeat(48));
    const unknownRow = screen.getByTestId(`project-row-${otherProject.id}`);
    expect(within(unknownRow).getByText('Not in this browser')).toBeInTheDocument();
  });

  it('marks the current project and switches to another project with a known key', async () => {
    const user = userEvent.setup();
    const currentProject = { ...EXISTING_PROJECT, id: '11111111-1111-4111-8111-111111111111' };
    const knownProject = {
      ...EXISTING_PROJECT,
      id: '22222222-2222-4222-8222-222222222222',
      name: 'chatbot-v2',
    };
    const lockedProject = {
      ...EXISTING_PROJECT,
      id: '33333333-3333-4333-8333-333333333333',
      name: 'internal-evals',
    };
    rememberProjectApiKey(currentProject.id, 'pk_current_project');
    rememberProjectApiKey(knownProject.id, 'pk_known_project');
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        jsonResponse({ projects: [currentProject, knownProject, lockedProject] })
      )
    );

    const router = renderProjectsPage({
      initialEntry: `/settings?project_id=${currentProject.id}#projects`,
    });

    const currentRow = await screen.findByTestId(`project-row-${currentProject.id}`);
    expect(currentRow).toHaveAttribute('aria-current', 'true');
    expect(within(currentRow).getByText('Current project')).toBeInTheDocument();
    expect(within(currentRow).queryByRole('button', { name: 'Switch' })).toBeNull();

    const lockedRow = screen.getByTestId(`project-row-${lockedProject.id}`);
    expect(within(lockedRow).getByText('Key needed')).toBeInTheDocument();
    expect(within(lockedRow).queryByRole('button', { name: 'Switch' })).toBeNull();

    const knownRow = screen.getByTestId(`project-row-${knownProject.id}`);
    await user.click(within(knownRow).getByRole('button', { name: 'Switch' }));

    expect(router.state.location.search).toBe(`?project_id=${knownProject.id}`);
    expect(router.state.location.hash).toBe('#projects');
    expect(await within(knownRow).findByText('Current project')).toBeInTheDocument();
    expect(within(currentRow).getByRole('button', { name: 'Switch' })).toBeInTheDocument();
  });

  it('lets local mode switch to any project without a stored key', async () => {
    const otherProject = {
      ...EXISTING_PROJECT,
      id: '22222222-2222-4222-8222-222222222222',
      name: 'chatbot-v2',
    };
    clearApiKey();
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => jsonResponse({ projects: [EXISTING_PROJECT, otherProject] }))
    );

    renderProjectsPage({ auth: { status: 'ready', local_mode_enabled: true } });

    const row = await screen.findByTestId(`project-row-${otherProject.id}`);
    expect(within(row).getByRole('button', { name: 'Switch' })).toBeInTheDocument();
    expect(screen.queryByText('Key needed')).toBeNull();
  });
});

function mockProjectListOnly() {
  return vi.fn(async (input: RequestInput, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString();
    const method = (init?.method ?? 'GET').toUpperCase();
    if (method === 'GET' && url.includes('/api/projects')) {
      return jsonResponse({ projects: [EXISTING_PROJECT] });
    }
    throw new Error(`unexpected ${method} ${url}`);
  });
}

function mutationRequests(fetchMock: ReturnType<typeof vi.fn>): string[] {
  return fetchMock.mock.calls
    .map(([input, init]) => {
      const url = typeof input === 'string' ? input : String(input);
      const method = ((init as RequestInit | undefined)?.method ?? 'GET').toUpperCase();
      return `${method} ${url}`;
    })
    .filter((call) => !call.startsWith('GET '));
}

async function openRotateDialogAndSubmit(
  user: ReturnType<typeof userEvent.setup>
): Promise<void> {
  await screen.findByText(EXISTING_PROJECT.name);
  const row = screen.getByTestId(`project-row-${EXISTING_PROJECT.id}`);
  await user.click(within(row).getByRole('button', { name: /rotate key/i }));
  const rotateDialog = await screen.findByRole('dialog', { name: /rotate key for/i });
  await user.click(within(rotateDialog).getByRole('button', { name: /^rotate key$/i }));
}
