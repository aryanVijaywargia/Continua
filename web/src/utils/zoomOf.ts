/**
 * How much bigger an element is drawn than its sizes in the code say (`--zoom` in globals.css).
 * getBoundingClientRect and the window count in pixels of the screen; a style, scrollTop and
 * clientHeight count in those of the code. A browser that has no currentCSSZoom does not tell them
 * apart either.
 */
export function zoomOf(element: Element): number {
  return (element as Element & { currentCSSZoom?: number }).currentCSSZoom ?? 1;
}
