import { useCallback, useRef, useState } from 'react';
import { zoomOf } from '../utils/zoomOf';

type Measured = 'height' | 'width';

/**
 * A size of the element given to the returned ref, kept current as it
 * resizes. It is 0 until an element is attached; the last size stays while
 * the ref moves from one element to another.
 */
function useElementSize<T extends HTMLElement>(
  side: Measured
): [number, (element: T | null) => void] {
  const [size, setSize] = useState(0);
  const observer = useRef<ResizeObserver | null>(null);

  const ref = useCallback(
    (element: T | null) => {
      observer.current?.disconnect();
      observer.current = null;
      if (!element) {
        return;
      }
      const measure = () => setSize(element.getBoundingClientRect()[side] / zoomOf(element));
      measure();
      if (typeof ResizeObserver !== 'undefined') {
        observer.current = new ResizeObserver(measure);
        observer.current.observe(element);
      }
    },
    [side]
  );

  return [size, ref];
}

export const useElementWidth = <T extends HTMLElement>() => useElementSize<T>('width');
export const useElementHeight = <T extends HTMLElement>() => useElementSize<T>('height');
