import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { ThemeProvider } from '../hooks/ThemeProvider';
import { THEME_STORAGE_KEY } from '../hooks/useTheme';
import { setMatchMediaMatches } from '../test/matchMedia';
import { ThemeMenu } from './ThemeMenu';

function renderMenu() {
  return render(
    <ThemeProvider>
      <ThemeMenu />
      <p>Outside</p>
    </ThemeProvider>
  );
}

function resetTheme() {
  localStorage.clear();
  document.documentElement.classList.remove('dark');
  delete document.documentElement.dataset.theme;
}

describe('ThemeMenu', () => {
  beforeEach(resetTheme);
  afterEach(resetTheme);

  it('offers System, Light and Dark and marks the chosen mode', async () => {
    setMatchMediaMatches(false);
    const user = userEvent.setup();
    renderMenu();

    await user.click(screen.getByRole('button', { name: 'Theme: System' }));

    const items = screen.getAllByRole('menuitemradio');
    expect(items.map((item) => item.textContent)).toEqual(['System', 'Light', 'Dark']);
    expect(screen.getByRole('menuitemradio', { name: 'System' })).toHaveAttribute(
      'aria-checked',
      'true'
    );
    expect(screen.getByRole('menuitemradio', { name: 'System' })).toHaveFocus();
  });

  it('applies the picked mode, closes, and returns focus to the button', async () => {
    setMatchMediaMatches(false);
    const user = userEvent.setup();
    renderMenu();

    await user.click(screen.getByRole('button', { name: 'Theme: System' }));
    await user.click(screen.getByRole('menuitemradio', { name: 'Dark' }));

    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('dark');
    expect(screen.getByRole('button', { name: 'Theme: Dark' })).toHaveFocus();
  });

  it('follows the device after System is picked again', async () => {
    setMatchMediaMatches(false);
    localStorage.setItem(THEME_STORAGE_KEY, 'light');
    const user = userEvent.setup();
    renderMenu();

    await user.click(screen.getByRole('button', { name: 'Theme: Light' }));
    await user.click(screen.getByRole('menuitemradio', { name: 'System' }));
    expect(document.documentElement.dataset.theme).toBe('light');

    setMatchMediaMatches(true);
    expect(await screen.findByRole('button', { name: 'Theme: System' })).toBeInTheDocument();
    expect(document.documentElement.dataset.theme).toBe('dark');
  });

  it('moves with the arrow keys and closes on Escape or an outside click', async () => {
    const user = userEvent.setup();
    renderMenu();

    await user.click(screen.getByRole('button', { name: 'Theme: System' }));
    await user.keyboard('{ArrowDown}');
    expect(screen.getByRole('menuitemradio', { name: 'Light' })).toHaveFocus();
    await user.keyboard('{ArrowUp}{ArrowUp}');
    expect(screen.getByRole('menuitemradio', { name: 'Dark' })).toHaveFocus();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Theme: System' })).toHaveFocus();

    await user.click(screen.getByRole('button', { name: 'Theme: System' }));
    await user.click(screen.getByText('Outside'));
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });
});
