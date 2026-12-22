/** Numbers for the axes and the lines of the charts. */

const TICKS = 4;

export interface Scale {
  /** The value at the top line. */
  top: number;
  ticks: number[];
}

/** Round values from 0 to at least the largest one, about four of them. */
export function scaleOf(largest: number, whole = false): Scale {
  const most = whole ? Math.max(largest, TICKS) : largest;
  if (most <= 0) return { top: 1, ticks: [0] };
  const rough = most / TICKS;
  const power = 10 ** Math.floor(Math.log10(rough));
  const part = rough / power;
  // Whole things, such as sessions, have no step of 2.5 below 10.
  const halves = !whole || power >= 10;
  const step =
    (part <= 1 ? 1 : part <= 2 ? 2 : part <= 2.5 && halves ? 2.5 : part <= 5 ? 5 : 10) * power;
  const count = Math.ceil(most / step - 1e-9);
  return {
    top: count * step,
    ticks: Array.from({ length: count + 1 }, (_, index) => index * step),
  };
}

/** The path of a line through values from left to right, and of the area below it. */
export function linePaths(values: readonly number[], top: number, width: number, height: number) {
  const step = values.length > 1 ? width / (values.length - 1) : 0;
  const points = values.map(
    (value, index) => `${(index * step).toFixed(1)} ${(height - (value / top) * height).toFixed(1)}`
  );
  const line = `M${points.join('L')}`;
  return { line, area: `M0 ${height}L${points.join('L')}L${width} ${height}z` };
}

/** Every how many slots one has its name below it, so that the names have room. */
export const nameStep = (slots: number) => (slots <= 10 ? 1 : Math.ceil(slots / 7));
