import { render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ClampedContent } from './ClampedContent';

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('ClampedContent', () => {
  it('keeps the show all button when ResizeObserver is missing', () => {
    vi.stubGlobal('ResizeObserver', undefined);

    render(
      <ClampedContent label="note">
        <p>Some text</p>
      </ClampedContent>
    );

    expect(screen.getByRole('button', { name: 'Show all of the note' })).toHaveAttribute(
      'aria-expanded',
      'false'
    );
    expect(screen.getByTestId('clamp-edge')).toBeInTheDocument();
  });
});
