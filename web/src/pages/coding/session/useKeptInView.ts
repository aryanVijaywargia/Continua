import { useEffect, useRef } from 'react';

/** For the selected row of a list that scrolls: when `key` changes, the list scrolls to it. */
export function useKeptInView<T extends HTMLElement>(key: string | undefined) {
  const rowRef = useRef<T>(null);
  useEffect(() => {
    // Not scrollIntoView, which also moves the page.
    const row = rowRef.current;
    const list = row?.offsetParent;
    if (!row || !list) return;
    const top = row.offsetTop;
    const bottom = top + row.offsetHeight;
    if (top < list.scrollTop) list.scrollTop = top;
    else if (bottom > list.scrollTop + list.clientHeight)
      list.scrollTop = bottom - list.clientHeight;
  }, [key]);
  return rowRef;
}
