/** For a button that goes away with its click, so that the Tab key goes on from the page. */
export const focusPage = () => document.querySelector('main')?.focus({ preventScroll: true });
