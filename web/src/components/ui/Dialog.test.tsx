import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useRef, useState, type ReactNode } from 'react';
import { describe, expect, it } from 'vitest';
import { Dialog } from './Dialog';

const button = (name: string) => screen.getByRole('button', { name });

/** A page whose button opens a dialog. With disableOpener the button is disabled after the dialog. */
function Page({ children, disableOpener }: { children?: ReactNode; disableOpener?: boolean }) {
  const [open, setOpen] = useState(false);
  const [closed, setClosed] = useState(false);
  const actionsRef = useRef<HTMLDivElement>(null);
  return (
    <>
      <div ref={actionsRef} role="group" aria-label="Actions" tabIndex={-1}>
        <button type="button" disabled={disableOpener && closed} onClick={() => setOpen(true)}>
          Open
        </button>
      </div>
      {open ? (
        <Dialog
          closeOnBackdrop
          className=""
          describedBy="text"
          label="Delete run"
          overlayClassName=""
          returnFocusRef={actionsRef}
          onClose={() => {
            setOpen(false);
            setClosed(true);
          }}
        >
          <p id="text">This cannot be undone.</p>
          {children}
        </Dialog>
      ) : null}
      <button type="button">After</button>
    </>
  );
}

async function openDialog(children?: ReactNode, disableOpener?: boolean) {
  const user = userEvent.setup();
  render(<Page disableOpener={disableOpener}>{children}</Page>);
  await user.click(button('Open'));
  return { dialog: screen.getByRole('dialog', { name: 'Delete run' }), user };
}

describe('Dialog', () => {
  it('has its label and description, and takes the focus when no control asks for it', async () => {
    const { dialog } = await openDialog(<button type="button">Yes</button>);

    expect(dialog).toHaveAttribute('aria-modal', 'true');
    expect(dialog).toHaveAccessibleDescription('This cannot be undone.');
    expect(dialog).toHaveFocus();
  });

  it('keeps Tab and Shift+Tab inside, past a disabled last control', async () => {
    const { user } = await openDialog(
      <>
        <button type="button">Yes</button>
        <button type="button" autoFocus>
          No
        </button>
        <button type="button" disabled>
          Maybe
        </button>
      </>
    );

    expect(button('No')).toHaveFocus();
    await user.tab();
    expect(button('Yes')).toHaveFocus();
    await user.tab({ shift: true });
    expect(button('No')).toHaveFocus();
  });

  it('keeps the focus when none of its controls can take it', async () => {
    const { dialog, user } = await openDialog();

    await user.tab();
    expect(dialog).toHaveFocus();
    await user.tab({ shift: true });
    expect(dialog).toHaveFocus();
  });

  it('takes the focus back from the page behind it', async () => {
    await openDialog(<button type="button">Yes</button>);

    button('After').focus();

    expect(button('Yes')).toHaveFocus();
  });

  it.each([
    ['Escape', (user: ReturnType<typeof userEvent.setup>) => user.keyboard('{Escape}')],
    [
      'a click on the backdrop',
      (user: ReturnType<typeof userEvent.setup>) => user.click(screen.getByTestId('dialog-backdrop')),
    ],
  ])('closes on %s and gives the focus back to its opener', async (_name, close) => {
    const { user } = await openDialog(
      <button type="button" autoFocus>
        Yes
      </button>
    );

    await close(user);

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(button('Open')).toHaveFocus();
  });

  it('gives the focus to the fallback when the opener is disabled', async () => {
    const { user } = await openDialog(undefined, true);

    await user.keyboard('{Escape}');

    expect(screen.getByRole('group', { name: 'Actions' })).toHaveFocus();
  });
});
