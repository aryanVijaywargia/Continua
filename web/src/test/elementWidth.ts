import { vi } from 'vitest';

/** Every element measures `width` px wide (jsdom has no layout). Undo with `vi.restoreAllMocks()`. */
export function mockElementWidth(width: number) {
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    x: 0,
    y: 0,
    top: 0,
    left: 0,
    right: width,
    bottom: 30,
    width,
    height: 30,
    toJSON: () => ({}),
  });
}
