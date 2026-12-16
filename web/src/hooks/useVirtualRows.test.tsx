import { act, renderHook } from '@testing-library/react';
import type { MutableRefObject } from 'react';
import { describe, expect, it } from 'vitest';
import { useVirtualRows } from './useVirtualRows';

const ROW_HEIGHT = 30;
const ROWS = Array.from({ length: 400 }, (_, index) => index);

/** A list pane `viewportHeight` px tall, scrolled to `scrollTop`. */
function renderList(viewportHeight: number, scrollTop: number) {
  const { result } = renderHook(() =>
    useVirtualRows({ estimatedRowHeight: ROW_HEIGHT, rows: ROWS })
  );
  const pane = document.createElement('div');
  Object.defineProperty(pane, 'clientHeight', { value: viewportHeight });
  pane.scrollTop = scrollTop;
  (result.current.containerRef as MutableRefObject<HTMLDivElement | null>).current = pane;

  const scrollTo = (index: number) => {
    act(() => result.current.scrollToIndex(index));
    return pane.scrollTop;
  };
  /** Where the row sits in the pane: its top and bottom offset from the pane top. */
  const rowInPane = (index: number) => ({
    top: index * ROW_HEIGHT - pane.scrollTop,
    bottom: (index + 1) * ROW_HEIGHT - pane.scrollTop,
  });
  return { rowInPane, scrollTo };
}

describe('useVirtualRows scrollToIndex', () => {
  it('keeps a row from below inside a short pane, with some context under it', () => {
    const { rowInPane, scrollTo } = renderList(237, 0);

    scrollTo(360);

    const row = rowInPane(360);
    expect(row.top).toBeGreaterThanOrEqual(0);
    // 8 rows of context would push the row above a 237 px pane; a third of it fits.
    expect(row.bottom).toBe(237 - 69);
  });

  it('keeps a row from above inside a short pane, with some context over it', () => {
    const { rowInPane, scrollTo } = renderList(237, 9000);

    scrollTo(100);

    const row = rowInPane(100);
    expect(row.top).toBe(69);
    expect(row.bottom).toBeLessThanOrEqual(237);
  });

  it('gives a row out of view at most 8 rows of context in a tall pane', () => {
    const { rowInPane, scrollTo } = renderList(900, 0);

    scrollTo(360);
    expect(rowInPane(360).bottom).toBe(900 - 8 * ROW_HEIGHT);

    scrollTo(10);
    expect(rowInPane(10).top).toBe(8 * ROW_HEIGHT);
  });

  it('moves a row the bottom edge cuts only as far as needed to show it', () => {
    const { rowInPane, scrollTo } = renderList(237, 0);

    // Row 7 spans 210-240 px; the pane shows 0-237 px.
    expect(scrollTo(7)).toBe(3);
    expect(rowInPane(7).bottom).toBe(237);
  });

  it('moves a row the top edge cuts only as far as needed to show it', () => {
    const { rowInPane, scrollTo } = renderList(237, 100);

    // Row 3 spans 90-120 px; the pane shows 100-337 px.
    expect(scrollTo(3)).toBe(90);
    expect(rowInPane(3).top).toBe(0);
  });

  it('leaves the pane alone when the row is already in view', () => {
    const { scrollTo } = renderList(237, 100);

    expect(scrollTo(5)).toBe(100);
  });
});
