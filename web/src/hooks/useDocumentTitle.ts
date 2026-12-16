import { useEffect } from 'react';

const APP_TITLE = 'Continua';

/**
 * The tab title for a page: the page part first, then the app name, for
 * example "Traces · Continua". Line breaks and tabs in a recorded name become
 * single spaces. No page part gives just "Continua".
 */
function formatDocumentTitle(title?: string): string {
  const pagePart = title?.replace(/\s+/g, ' ').trim();
  return pagePart ? `${pagePart} · ${APP_TITLE}` : APP_TITLE;
}

/** Sets the tab title while the page is mounted and puts back "Continua" after. */
export function useDocumentTitle(title?: string): void {
  const documentTitle = formatDocumentTitle(title);

  useEffect(() => {
    document.title = documentTitle;
    return () => {
      document.title = APP_TITLE;
    };
  }, [documentTitle]);
}
