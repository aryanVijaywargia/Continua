/**
 * How much bigger an element is drawn than its sizes in the code say (`--zoom` in globals.css).
 * getBoundingClientRect counts in pixels of the screen; a style, scrollTop and clientHeight count
 * in those of the code. A browser that has no currentCSSZoom does not tell them apart either.
 */
export function zoomOf(element: Element): number {
  return (element as Element & { currentCSSZoom?: number }).currentCSSZoom ?? 1;
}

/** The height of the window in the pixels of the code, also in a browser without currentCSSZoom. */
export function windowHeightFor(element: Element): number {
  const zoom = parseFloat(getComputedStyle(element).getPropertyValue('--zoom')) || 1;
  return window.innerHeight / zoom;
}
