import { render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { useElementHeight } from './useElementWidth';

function Measured() {
  const [height, ref] = useElementHeight<HTMLDivElement>();
  return <div ref={ref}>{height} high</div>;
}

afterEach(() => {
  vi.restoreAllMocks();
  delete (Element.prototype as { currentCSSZoom?: number }).currentCSSZoom;
});

it('measures in the pixels of the code, also where everything is drawn bigger', () => {
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 300, 60));
  const { unmount } = render(<Measured />);
  expect(screen.getByText('60 high')).toBeInTheDocument();
  unmount();

  Object.defineProperty(Element.prototype, 'currentCSSZoom', { configurable: true, value: 1.2 });
  render(<Measured />);
  expect(screen.getByText('50 high')).toBeInTheDocument();
});
