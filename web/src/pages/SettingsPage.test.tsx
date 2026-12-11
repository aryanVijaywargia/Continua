import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { RouterProvider, createMemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { clearApiKey, setApiKey, type Project } from '../api/client';
import { RuntimeAuthStateProvider, type RuntimeAuthState } from '../auth/runtime';
import { ThemeProvider } from '../hooks/ThemeProvider';
import { buildProjectPath } from '../utils/projectSearchParams';
import { jsonResponse } from './testUtils';
import { ProjectsRoute, SettingsPage } from './SettingsPage';

const PROJECT: Project = {
  id: '123e4567-e89b-12d3-a456-426614174000',
  name: 'Primary Project',
  created_at: '2026-05-01T00:00:00.000Z',
  updated_at: '2026-05-01T00:00:00.000Z',
};
// The server's key format: pk_ and 52 lowercase base32 characters.
const VALID_KEY = `pk_${'k'.repeat(48)}w4xy`;

function stubProjects(body: { authenticated_project_id?: string; projects: Project[] }) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => jsonResponse(body))
  );
}

function renderSettings({
  auth = { status: 'ready' },
  initialEntry = '/settings',
}: { auth?: RuntimeAuthState; initialEntry?: string } = {}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  const router = createMemoryRouter(
    [
      { path: '/settings', element: <SettingsPage /> },
      { path: '/projects', element: <ProjectsRoute /> },
      { path: '/dashboard', element: <div>Demo dashboard</div> },
    ],
    { initialEntries: [initialEntry] }
  );
  render(
    <QueryClientProvider client={queryClient}>
      <ThemeProvider>
        <RuntimeAuthStateProvider auth={auth}>
          <RouterProvider router={router} />
        </RuntimeAuthStateProvider>
      </ThemeProvider>
    </QueryClientProvider>
  );
  return router;
}

beforeEach(() => {
  clearApiKey();
  stubProjects({ projects: [PROJECT] });
});

afterEach(() => {
  // Unmount first: clearing the key notifies the mounted Access section.
  cleanup();
  clearApiKey();
  window.localStorage.clear();
  vi.restoreAllMocks();
});

describe('SettingsPage', () => {
  it('shows the projects, access, and appearance sections', async () => {
    renderSettings();

    expect(await screen.findByRole('heading', { name: 'Settings' })).toBeInTheDocument();
    expect(screen.getByText('Projects are now a part of this page.')).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Projects' })).toHaveAttribute('id', 'projects');
    expect(screen.getByRole('region', { name: 'Access' })).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Appearance' })).toBeInTheDocument();
    expect(await screen.findByTestId(`project-row-${PROJECT.id}`)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^System\b/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Light\b/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Dark\b/ })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Sign out' })).not.toBeInTheDocument();
  });

  it('switches the theme from the appearance group', async () => {
    const user = userEvent.setup();
    renderSettings();

    const group = await screen.findByRole('group', { name: 'Theme' });
    const button = (name: string) => within(group).getByRole('button', { name });

    await user.click(button('Light'));
    expect(button('Light')).toHaveAttribute('aria-pressed', 'true');
    expect(document.documentElement).not.toHaveClass('dark');
    expect(screen.queryByText(/Follows this device/)).not.toBeInTheDocument();

    await user.click(button('Dark'));
    expect(button('Dark')).toHaveAttribute('aria-pressed', 'true');
    expect(button('Light')).toHaveAttribute('aria-pressed', 'false');
    expect(document.documentElement).toHaveClass('dark');

    await user.click(button('System'));
    expect(button('System')).toHaveAttribute('aria-pressed', 'true');
    expect(
      screen.getByText('Follows this device. The dark theme is in use now.')
    ).toBeInTheDocument();
  });

  it('redirects the settings route back to the dashboard in public demo mode', () => {
    renderSettings({
      auth: {
        status: 'ready',
        public_demo_enabled: true,
        public_demo_label: 'Sample data',
      },
    });

    expect(screen.getByText('Demo dashboard')).toBeInTheDocument();
  });

  it('links to engine projection repair while preserving project scope', async () => {
    renderSettings({ initialEntry: `/settings?project_id=${PROJECT.id}` });

    const link = (await screen.findByText('Engine projection repair')).closest('a');

    expect(link).toHaveAttribute(
      'href',
      buildProjectPath('/tools/engine-projections', PROJECT.id)
    );
  });

  it('saves only a key in the server format, then clears it', async () => {
    const user = userEvent.setup();
    renderSettings();

    const access = await screen.findByRole('region', { name: 'Access' });
    const input = within(access).getByLabelText('Project API key');
    const save = within(access).getByRole('button', { name: 'Save key' });
    expect(within(access).getByText('No key saved in this browser.')).toBeInTheDocument();
    expect(save).toBeDisabled();

    await user.type(input, 'pk_settings_key');
    await user.click(save);

    expect(within(access).getByRole('alert')).toHaveTextContent(
      /not a full project API key/
    );
    expect(input).toHaveAttribute('aria-invalid', 'true');
    expect(input).toHaveAccessibleDescription(/not a full project API key/);
    expect(window.localStorage.getItem('continua_api_key')).toBeNull();

    await user.clear(input);
    await user.type(input, 'any string');
    await user.click(save);
    expect(within(access).getByRole('alert')).toHaveTextContent(/no spaces/);

    await user.clear(input);
    expect(within(access).queryByRole('alert')).toBeNull();
    await user.type(input, `  ${VALID_KEY} `);
    await user.click(save);

    expect(window.localStorage.getItem('continua_api_key')).toBe(VALID_KEY);
    expect(within(access).queryByRole('alert')).toBeNull();
    expect(within(access).getByText(/Saved in this browser/)).toHaveTextContent(
      'Saved in this browser: pk_…w4xy'
    );

    await user.click(within(access).getByRole('button', { name: 'Clear key' }));

    expect(window.localStorage.getItem('continua_api_key')).toBeNull();
    expect(within(access).getByText('No key saved in this browser.')).toBeInTheDocument();
    expect(input).toHaveValue('');
  });

  it('names the project that the saved key opens', async () => {
    setApiKey(VALID_KEY);
    stubProjects({ authenticated_project_id: PROJECT.id, projects: [PROJECT] });

    renderSettings();

    const access = await screen.findByRole('region', { name: 'Access' });
    expect(
      await within(access).findByText(/Saved in this browser/)
    ).toHaveTextContent('Saved in this browser: pk_…w4xy (Primary Project)');
  });

  it('says that local mode does not use a saved key', async () => {
    setApiKey(VALID_KEY);
    renderSettings({ auth: { status: 'ready', local_mode_enabled: true } });

    const access = await screen.findByRole('region', { name: 'Access' });
    expect(within(access).getByTestId('local-mode-key-note')).toHaveTextContent(
      'Local mode is on. The server accepts requests from this computer without a key, so the console does not send a saved key.'
    );
    expect(within(access).getByText(/Saved in this browser/)).toHaveTextContent(
      'Saved in this browser: pk_…w4xy. Not used in local mode.'
    );
  });

  it('follows a key that the shell clears or replaces', async () => {
    setApiKey(VALID_KEY);
    renderSettings();

    const access = await screen.findByRole('region', { name: 'Access' });
    expect(within(access).getByText(/Saved in this browser/)).toBeInTheDocument();

    act(() => clearApiKey());
    expect(within(access).getByText('No key saved in this browser.')).toBeInTheDocument();
    expect(within(access).getByLabelText('Project API key')).toHaveValue('');

    act(() => setApiKey(`pk_${'z'.repeat(52)}`));
    expect(within(access).getByText(/Saved in this browser/)).toHaveTextContent('pk_…zzzz');
  });
});

describe('ProjectsRoute', () => {
  it('redirects to the Settings projects section and keeps project_id', async () => {
    setApiKey(VALID_KEY);
    const router = renderSettings({ initialEntry: `/projects?project_id=${PROJECT.id}` });

    expect(await screen.findByTestId(`project-row-${PROJECT.id}`)).toBeInTheDocument();
    expect(router.state.location.pathname).toBe('/settings');
    expect(router.state.location.search).toBe(`?project_id=${PROJECT.id}`);
    expect(router.state.location.hash).toBe('#projects');
  });

  it('renders Settings in place before this browser has a key', async () => {
    stubProjects({ projects: [] });
    const router = renderSettings({ initialEntry: '/projects' });

    expect(await screen.findByTestId('projects-first-run-hero')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Settings' })).toBeInTheDocument();
    expect(router.state.location.pathname).toBe('/projects');
  });

  it('renders Settings in place while local mode has no project', async () => {
    stubProjects({ projects: [] });
    const router = renderSettings({
      auth: { status: 'ready', local_mode_enabled: true },
      initialEntry: '/projects',
    });

    expect(await screen.findByLabelText('New project name')).toBeInTheDocument();
    expect(router.state.location.pathname).toBe('/projects');
  });
});
