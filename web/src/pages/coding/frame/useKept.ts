import { useCallback, useState } from 'react';
import { keep } from '../view';

/** A state that the browser keeps. */
export function useKept<T>(
  key: string,
  /** Another version of Continua can have written it. */
  isValid: (value: unknown) => value is T,
  start: T
): [T, (next: T) => void] {
  const [value, setValue] = useState<T>(() => {
    try {
      const kept: unknown = JSON.parse(localStorage.getItem(key) ?? 'null');
      return isValid(kept) ? kept : start;
    } catch {
      return start;
    }
  });
  const change = useCallback(
    (next: T) => {
      setValue(next);
      keep(() => localStorage.setItem(key, JSON.stringify(next)));
    },
    [key]
  );
  return [value, change];
}
