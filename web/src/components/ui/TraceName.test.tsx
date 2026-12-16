import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import {
  recordedName,
  sessionLabel,
  stepLabel,
  traceLabel,
  UNNAMED_SESSION_LABEL,
  UNNAMED_STEP_LABEL,
  UNNAMED_TRACE_LABEL,
} from '../../utils/format';
import { SessionName, StepName, TraceName } from './TraceName';

const NO_NAMES = [undefined, null, '', '   ', ' \n\t '];

describe('name rule', () => {
  it.each(NO_NAMES)('treats %j as no name', (name) => {
    expect(recordedName(name)).toBeNull();
    expect(traceLabel(name)).toBe(UNNAMED_TRACE_LABEL);
    expect(stepLabel(name)).toBe(UNNAMED_STEP_LABEL);
    expect(sessionLabel(name, name)).toBe(UNNAMED_SESSION_LABEL);
  });

  it('labels a session by its name, else by its external ID', () => {
    expect(sessionLabel('  Checkout  ', 'conv-1')).toBe('Checkout');
    expect(sessionLabel('   ', '  conv-1  ')).toBe('conv-1');
    expect(sessionLabel(undefined, 'conv-1')).toBe('conv-1');
  });

  it('keeps a recorded name without its outer white space', () => {
    expect(recordedName('  checkout  ')).toBe('checkout');
    expect(traceLabel('  checkout  ')).toBe('checkout');
    expect(stepLabel('  charge.create  ')).toBe('charge.create');
  });
});

describe.each([
  { component: 'TraceName', Name: TraceName, fallback: UNNAMED_TRACE_LABEL },
  { component: 'StepName', Name: StepName, fallback: UNNAMED_STEP_LABEL },
])('$component', ({ Name, fallback }) => {
  it.each(NO_NAMES)(`shows the muted "${fallback}" label for %j`, (name) => {
    render(<Name name={name} />);

    expect(screen.getByText(fallback)).toHaveClass('text-fg-3');
  });

  it('shows a recorded name as plain text', () => {
    const { container } = render(<Name name="checkout" />);

    expect(container).toHaveTextContent(/^checkout$/);
    expect(container.querySelector('.text-fg-3')).toBeNull();
  });
});

describe('SessionName', () => {
  it.each(NO_NAMES)('shows the muted "Unnamed session" label for %j', (value) => {
    render(<SessionName name={value} externalId={value} />);

    expect(screen.getByText(UNNAMED_SESSION_LABEL)).toHaveClass('text-fg-3');
  });

  it.each([
    ['Checkout', 'conv-1', 'Checkout'],
    ['   ', 'conv-1', 'conv-1'],
    [undefined, 'conv-1', 'conv-1'],
  ])('shows name %j with external ID %j as plain text %j', (name, externalId, label) => {
    const { container } = render(<SessionName name={name} externalId={externalId} />);

    expect(container).toHaveTextContent(new RegExp(`^${label}$`));
    expect(container.querySelector('.text-fg-3')).toBeNull();
  });
});
