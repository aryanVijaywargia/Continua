import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { onUnauthorized, setAccessToken } from '../api/client';
import { ThemeProvider } from '../hooks/ThemeProvider';
import { renderTraceRoutes } from './testUtils';
import { SettingsPage } from './SettingsPage';

afterEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  vi.restoreAllMocks();
});

function renderSettingsPage(initialEntry = '/settings') {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[initialEntry]}>
        <Routes>
          <Route path="/settings" element={<SettingsPage />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>
  );
}

describe('SettingsPage', () => {
  it('shows the theme controls and no credential settings on a server without a token', async () => {
    renderTraceRoutes(['/settings']);

    expect(
      await screen.findByRole('heading', {
        name: 'Settings',
      })
    ).toBeInTheDocument();
    expect(screen.getByText('Console preferences and operator tools.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^System\b/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Light\b/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Dark\b/ })).toBeInTheDocument();
    expect(screen.queryByText(/API key/i)).not.toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Access token' })).not.toBeInTheDocument();
  });

  it('switches the theme from the appearance group', async () => {
    const user = userEvent.setup();
    renderTraceRoutes(['/settings']);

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

  it('links to the engine health repair section while preserving project scope', () => {
    const projectId = '123e4567-e89b-12d3-a456-426614174000';
    renderSettingsPage(`/settings?project_id=${projectId}`);

    const link = screen
      .getByText('Engine projection repair')
      .closest('a');

    expect(link).toHaveAttribute(
      'href',
      `/tools/engine-health?project_id=${projectId}#projection-repair`
    );
  });

  it('forgets the access token and asks for a new one', async () => {
    const user = userEvent.setup();
    const listener = vi.fn();
    const unsubscribe = onUnauthorized(listener);
    setAccessToken('server-token');
    renderSettingsPage();

    await user.click(screen.getByRole('button', { name: 'Forget token' }));

    expect(window.sessionStorage.getItem('continua_access_token')).toBeNull();
    expect(listener).toHaveBeenCalledWith(false);
    unsubscribe();
  });
});
