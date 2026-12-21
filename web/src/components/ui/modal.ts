/** While a modal dialog is open, the shortcuts of the page behind it do nothing. */
export function isModalOpen(): boolean {
  return document.querySelector('[aria-modal="true"]') !== null;
}
