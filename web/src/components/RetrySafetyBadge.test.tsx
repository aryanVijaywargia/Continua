import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { RetrySafetyBadge } from './RetrySafetyBadge';

describe('RetrySafetyBadge', () => {
  it.each([
    ['retryable', 'Retryable', 'text-ok'],
    ['unsafe', 'Retry unsafe', 'text-err'],
    ['unknown', 'Retry safety unknown', 'text-warn'],
  ] as const)('renders %s with a readable label and theme tone', (classification, label, tone) => {
    render(
      <RetrySafetyBadge
        classification={classification}
        variant="compact"
        title="Why"
      />
    );

    const badge = screen.getByText(label);
    expect(badge).toHaveClass(tone);
    expect(badge).toHaveAttribute('title', 'Why');
    expect(badge.className).not.toContain('#');
  });

  it('supports compact and full variants', () => {
    const { rerender } = render(
      <RetrySafetyBadge classification="retryable" variant="compact" />
    );

    expect(screen.getByText('Retryable')).toHaveClass('text-[11px]');

    rerender(<RetrySafetyBadge classification="retryable" variant="full" />);
    expect(screen.getByText('Retryable')).toHaveClass('text-xs');
  });

  it('passes through aria-labels', () => {
    render(
      <RetrySafetyBadge
        classification="unsafe"
        variant="full"
        aria-label="Retry safety advisory: unsafe. Inferred from effect metadata."
      />
    );

    expect(
      screen.getByLabelText(
        'Retry safety advisory: unsafe. Inferred from effect metadata.'
      )
    ).toBeInTheDocument();
  });
});
