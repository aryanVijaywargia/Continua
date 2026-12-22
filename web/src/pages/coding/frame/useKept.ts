import { useCallback, useState } from 'react';
import { keep } from '../view';

/** A state that the browser keeps: for the tab, or for all the time. */
export function useKept<T>(
  storage: 'localStorage' | 'sessionStorage',
  key: string,
  /** Another version of Continua can have written it. */
  isValid: (value: unknown) => value is T,
  start: T
): [T, (next: T) => void] {
  const [value, setValue] = useState<T>(() => {
    try {
      const kept: unknown = JSON.parse(window[storage].getItem(key) ?? 'null');
      return isValid(kept) ? kept : start;
    } catch {
      return start;
    }
  });
  const change = useCallback(
    (next: T) => {
      setValue(next);
      keep(() => window[storage].setItem(key, JSON.stringify(next)));
    },
    [key, storage]
  );
  return [value, change];
}
