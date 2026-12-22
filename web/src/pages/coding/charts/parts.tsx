import type { ReactNode } from 'react';
import { Dot } from '../kit';

/** Marks a moment in a chart: a change to the setup, or a new model. */
export function Diamond() {
  return (
    <span aria-hidden="true" className="inline-block h-[7px] w-[7px] shrink-0 rotate-45 bg-fg-2" />
  );
}

export function Legend({ children }: { children: ReactNode }) {
  return (
    <div className="mt-2.5 flex flex-wrap items-center gap-x-3.5 gap-y-1 text-xs text-fg-3">
      {children}
    </div>
  );
}

export function LegendItem({ children, color }: { children: ReactNode; color?: string }) {
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      {color ? <Dot color={color} /> : <Diamond />}
      <span className="truncate">{children}</span>
    </span>
  );
}

/** A line across a chart with its value beside it. `at` is its height from 0 to 1. */
export function Tick({ at, children }: { at: number; children: ReactNode }) {
  return (
    <div
      aria-hidden="true"
      className="absolute inset-x-0 border-t border-line"
      style={{ bottom: `${at * 100}%` }}
    >
      <span className="absolute right-full top-[-9px] mr-2 whitespace-nowrap text-[11px] leading-[18px] text-fg-3">
        {children}
      </span>
    </div>
  );
}
