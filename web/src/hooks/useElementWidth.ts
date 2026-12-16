import { useCallback, useRef, useState } from 'react';

/**
 * The width of the element given to the returned ref, kept current as it
 * resizes. It is 0 until an element is attached; the last width stays while
 * the ref moves from one element to another.
 */
export function useElementWidth<T extends HTMLElement>(): [number, (element: T | null) => void] {
  const [width, setWidth] = useState(0);
  const observer = useRef<ResizeObserver | null>(null);

  const ref = useCallback((element: T | null) => {
    observer.current?.disconnect();
    observer.current = null;
    if (!element) {
      return;
    }
    const measure = () => setWidth(element.getBoundingClientRect().width);
    measure();
    if (typeof ResizeObserver !== 'undefined') {
      observer.current = new ResizeObserver(measure);
      observer.current.observe(element);
    }
  }, []);

  return [width, ref];
}
