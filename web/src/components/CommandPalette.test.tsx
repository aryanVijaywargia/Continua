import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { CommandPalette, type CommandPaletteCommand } from './CommandPalette';
import { Dialog } from './ui/Dialog';

function renderCommandPalette(commands: CommandPaletteCommand[]) {
  return render(<CommandPalette commands={commands} />);
}

const commands: CommandPaletteCommand[] = [
  {
    id: 'traces',
    title: 'Go to Traces',
    keywords: ['navigate', 'trace'],
    action: vi.fn(),
  },
  {
    id: 'sessions',
    title: 'Go to Sessions',
    keywords: ['navigate', 'session'],
    action: vi.fn(),
  },
  {
    id: 'theme',
    title: 'Toggle Theme',
    keywords: ['appearance', 'dark', 'light'],
    action: vi.fn(),
  },
];

describe('CommandPalette', () => {
  it('filters commands as the search query changes', async () => {
    const user = userEvent.setup();
    renderCommandPalette(commands);

    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    await user.type(screen.getByRole('combobox', { name: 'Search commands' }), 'theme');

    expect(screen.getByRole('option', { name: /Toggle Theme/ })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: /Go to Traces/ })).not.toBeInTheDocument();
  });

  it('supports arrow-key navigation and Enter to execute the active command', async () => {
    const user = userEvent.setup();
    const themeAction = commands[2].action as ReturnType<typeof vi.fn>;
    renderCommandPalette(commands);

    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    const input = screen.getByRole('combobox', { name: 'Search commands' });

    await user.type(input, 'toggle');
    fireEvent.keyDown(input, { key: 'ArrowDown' });
    fireEvent.keyDown(input, { key: 'Enter' });

    expect(themeAction).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole('combobox', { name: 'Search commands' })).not.toBeInTheDocument();
  });

  it('opens from the global shortcut and suppresses activation inside text inputs, textareas, and contenteditable elements', () => {
    render(
      <div>
        <input aria-label="Plain input" />
        <textarea aria-label="Plain textarea" />
        <div aria-label="Editable div" contentEditable />
        <CommandPalette commands={commands} />
      </div>
    );

    const textInput = screen.getByLabelText('Plain input');
    textInput.focus();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.queryByRole('combobox', { name: 'Search commands' })).not.toBeInTheDocument();

    const textArea = screen.getByLabelText('Plain textarea');
    textArea.focus();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.queryByRole('combobox', { name: 'Search commands' })).not.toBeInTheDocument();

    const editable = screen.getByLabelText('Editable div');
    editable.focus();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.queryByRole('combobox', { name: 'Search commands' })).not.toBeInTheDocument();

    editable.blur();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.getByRole('combobox', { name: 'Search commands' })).toBeInTheDocument();
  });

  it('runs no command on the Enter that ends a composed character', () => {
    const action = vi.fn();
    renderCommandPalette([{ id: 'one', title: 'One', action }]);
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const search = screen.getByRole('combobox', { name: 'Search commands' });
    fireEvent.keyDown(search, { key: 'Enter', isComposing: true });
    expect(action).not.toHaveBeenCalled();
    fireEvent.keyDown(search, { key: 'Enter' });
    expect(action).toHaveBeenCalledTimes(1);
  });

  it('gives the focus back when it closes without a command', async () => {
    const user = userEvent.setup();
    renderCommandPalette(commands);
    const field = document.createElement('textarea');
    field.dataset.paletteShortcut = '';
    document.body.append(field);
    field.focus();
    await user.keyboard('{Control>}k{/Control}');
    expect(screen.getByRole('combobox', { name: 'Search commands' })).toHaveFocus();
    await user.keyboard('{Escape}');
    expect(field).toHaveFocus();
    field.remove();
  });

  it('keeps Tab inside, and gives the focus back to its button', async () => {
    const user = userEvent.setup();
    renderCommandPalette(commands);
    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));

    await user.tab({ shift: true });
    expect(screen.getByRole('option', { name: /Toggle Theme/ })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole('combobox', { name: 'Search commands' })).toHaveFocus();

    await user.keyboard('{Enter}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Search or jump to/i })).toHaveFocus();
  });

  it('does not open from the shortcut behind another dialog', async () => {
    const user = userEvent.setup();
    render(
      <>
        <CommandPalette commands={commands} />
        <Dialog className="" label="Other" overlayClassName="" onClose={() => {}}>
          <button type="button">Yes</button>
        </Dialog>
      </>
    );

    await user.keyboard('{Control>}k{/Control}');

    expect(screen.getAllByRole('dialog')).toHaveLength(1);
  });

  it('closes from the global shortcut while open and dismisses on backdrop click', async () => {
    const user = userEvent.setup();
    renderCommandPalette(commands);

    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.getByRole('combobox', { name: 'Search commands' })).toBeInTheDocument();

    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.queryByRole('combobox', { name: 'Search commands' })).not.toBeInTheDocument();

    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.getByRole('combobox', { name: 'Search commands' })).toBeInTheDocument();

    await user.click(screen.getByTestId('dialog-backdrop'));
    expect(screen.queryByRole('combobox', { name: 'Search commands' })).not.toBeInTheDocument();
  });
});
