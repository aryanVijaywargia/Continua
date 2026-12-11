import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { ProjectSwitcher } from './ProjectSwitcher';

const PROJECTS = [
  { id: 'p-support', name: 'acme-support' },
  { id: 'p-chatbot', name: 'chatbot-v2' },
  { id: 'p-evals', name: 'internal-evals' },
];

function renderSwitcher({
  canSwitch = true,
  selectedProject = PROJECTS[1],
}: { canSwitch?: boolean; selectedProject?: (typeof PROJECTS)[number] } = {}) {
  const onProjectChange = vi.fn();
  render(
    <MemoryRouter>
      <ProjectSwitcher
        canSwitch={canSwitch}
        manageHref="/projects?project_id=p-chatbot"
        onProjectChange={onProjectChange}
        projects={PROJECTS}
        selectedProject={selectedProject}
      />
      <button type="button">Outside</button>
    </MemoryRouter>
  );
  return {
    chip: () => screen.getByRole('button', { name: `Active project: ${selectedProject.name}` }),
    onProjectChange,
    user: userEvent.setup(),
  };
}

describe('ProjectSwitcher', () => {
  it('names the project without a menu when switching is not allowed', () => {
    renderSwitcher({ canSwitch: false });

    expect(screen.getByText('chatbot-v2')).toBeInTheDocument();
    expect(screen.getByText('C')).toHaveAttribute('aria-hidden', 'true');
    expect(screen.queryByRole('button', { name: /Active project/ })).not.toBeInTheDocument();
  });

  it('opens a menu of projects on click with the current project checked and focused', async () => {
    const { chip, user } = renderSwitcher();

    expect(chip()).toHaveAttribute('aria-haspopup', 'menu');
    expect(chip()).toHaveAttribute('aria-expanded', 'false');
    await user.click(chip());

    const menu = screen.getByRole('menu', { name: 'Switch project' });
    expect(chip()).toHaveAttribute('aria-expanded', 'true');
    expect(chip()).toHaveAttribute('aria-controls', menu.id);
    expect(
      screen.getAllByRole('menuitemradio').map((item) => [
        item.textContent,
        item.getAttribute('aria-checked'),
      ])
    ).toEqual([
      ['Aacme-support', 'false'],
      ['Cchatbot-v2', 'true'],
      ['Iinternal-evals', 'false'],
    ]);
    expect(screen.getByRole('menuitemradio', { name: 'chatbot-v2' })).toHaveFocus();
    expect(screen.getByRole('menuitem', { name: 'Manage projects' })).toHaveAttribute(
      'href',
      '/projects?project_id=p-chatbot'
    );
  });

  it('switches to the chosen project and returns focus to the chip', async () => {
    const { chip, onProjectChange, user } = renderSwitcher();

    await user.click(chip());
    await user.click(screen.getByRole('menuitemradio', { name: 'internal-evals' }));

    expect(onProjectChange).toHaveBeenCalledWith('p-evals');
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(chip()).toHaveFocus();
  });

  it('closes without switching when the current project is chosen', async () => {
    const { chip, onProjectChange, user } = renderSwitcher();

    await user.click(chip());
    await user.click(screen.getByRole('menuitemradio', { name: 'chatbot-v2' }));

    expect(onProjectChange).not.toHaveBeenCalled();
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });

  it('moves through the menu with the arrow, Home, and End keys', async () => {
    const { chip, onProjectChange, user } = renderSwitcher();

    chip().focus();
    await user.keyboard('{ArrowDown}');
    expect(screen.getByRole('menuitemradio', { name: 'chatbot-v2' })).toHaveFocus();

    await user.keyboard('{ArrowDown}');
    expect(screen.getByRole('menuitemradio', { name: 'internal-evals' })).toHaveFocus();
    await user.keyboard('{ArrowDown}');
    expect(screen.getByRole('menuitem', { name: 'Manage projects' })).toHaveFocus();
    await user.keyboard('{ArrowDown}');
    expect(screen.getByRole('menuitemradio', { name: 'acme-support' })).toHaveFocus();
    await user.keyboard('{ArrowUp}');
    expect(screen.getByRole('menuitem', { name: 'Manage projects' })).toHaveFocus();
    await user.keyboard('{Home}');
    expect(screen.getByRole('menuitemradio', { name: 'acme-support' })).toHaveFocus();
    await user.keyboard('{End}');
    expect(screen.getByRole('menuitem', { name: 'Manage projects' })).toHaveFocus();

    await user.keyboard('{ArrowUp}{Enter}');
    expect(onProjectChange).toHaveBeenCalledWith('p-evals');
    expect(chip()).toHaveFocus();
  });

  it('opens on ArrowUp with the last item focused', async () => {
    const { chip, user } = renderSwitcher();

    chip().focus();
    await user.keyboard('{ArrowUp}');

    expect(screen.getByRole('menuitem', { name: 'Manage projects' })).toHaveFocus();
  });

  it('closes on Escape and returns focus to the chip', async () => {
    const { chip, onProjectChange, user } = renderSwitcher();

    chip().focus();
    await user.keyboard('{Enter}');
    expect(screen.getByRole('menu')).toBeInTheDocument();
    await user.keyboard('{Escape}');

    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(chip()).toHaveFocus();
    expect(onProjectChange).not.toHaveBeenCalled();
  });

  it('closes on Tab and hands focus back to the chip for the browser to move on from', async () => {
    const { chip, user } = renderSwitcher();

    await user.click(chip());
    fireEvent.keyDown(screen.getByRole('menuitemradio', { name: 'chatbot-v2' }), { key: 'Tab' });

    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(chip()).toHaveFocus();
  });

  it('closes on a click outside the menu', async () => {
    const { chip, user } = renderSwitcher();

    await user.click(chip());
    await user.click(screen.getByRole('button', { name: 'Outside' }));

    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(chip()).toHaveAttribute('aria-expanded', 'false');
  });
});
