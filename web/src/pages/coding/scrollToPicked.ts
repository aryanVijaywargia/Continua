import { useEffect, useRef } from 'react';

/** Brings the card of the picked one into view after a pick, where it stands below the list. */
export function useScrollToPicked<T extends HTMLElement>(
  picked: string | undefined,
  isBelow: boolean
) {
  const card = useRef<T>(null);
  const shown = useRef(picked);
  useEffect(() => {
    if (shown.current === picked) return;
    shown.current = picked;
    if (isBelow) card.current?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }, [isBelow, picked]);
  return card;
}
