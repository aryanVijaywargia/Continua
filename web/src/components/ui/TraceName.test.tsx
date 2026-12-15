import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { recordedTraceName, traceLabel, UNNAMED_TRACE_LABEL } from '../../utils/format';
import { TraceName } from './TraceName';

const NO_NAMES = [undefined, null, '', '   ', ' \n\t '];

describe('trace name rule', () => {
  it.each(NO_NAMES)('treats %j as no name', (name) => {
    expect(recordedTraceName(name)).toBeNull();
    expect(traceLabel(name)).toBe(UNNAMED_TRACE_LABEL);
  });

  it('keeps a recorded name without its outer white space', () => {
    expect(recordedTraceName('  checkout  ')).toBe('checkout');
    expect(traceLabel('  checkout  ')).toBe('checkout');
  });
});

describe('TraceName', () => {
  it.each(NO_NAMES)('shows the muted unnamed-trace label for %j', (name) => {
    render(<TraceName name={name} />);

    expect(screen.getByText(UNNAMED_TRACE_LABEL)).toHaveClass('text-fg-3');
  });

  it('shows a recorded name as plain text', () => {
    const { container } = render(<TraceName name="checkout" />);

    expect(container).toHaveTextContent(/^checkout$/);
    expect(container.querySelector('.text-fg-3')).toBeNull();
  });
});
