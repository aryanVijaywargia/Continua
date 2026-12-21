import { useCallback, useState } from 'react';

const DRAFT_STORAGE_KEY = 'continua_policy_draft';

/** The text of the user that is not saved yet, and the policy version that it comes from. */
export interface PolicyDraft {
  baseVersion: number;
  text: string;
}

function readDraft(): PolicyDraft | null {
  const stored = window.sessionStorage.getItem(DRAFT_STORAGE_KEY);
  return stored ? (JSON.parse(stored) as PolicyDraft) : null;
}

/** Stores the draft, and returns false when the browser tab has no room for it. */
function storeDraft(draft: PolicyDraft): boolean {
  try {
    window.sessionStorage.setItem(DRAFT_STORAGE_KEY, JSON.stringify(draft));
    return true;
  } catch {
    // An older draft must not come back in place of this one.
    window.sessionStorage.removeItem(DRAFT_STORAGE_KEY);
    return false;
  }
}

/**
 * The draft of the policy. The browser tab keeps it, so it is there again after the user opens
 * another page, reloads, or enters a new access token. isKept is false when the tab could not.
 */
export function usePolicyDraft() {
  const [{ draft, isKept }, setState] = useState(() => ({ draft: readDraft(), isKept: true }));

  const setDraft = useCallback((next: PolicyDraft) => {
    setState({ draft: next, isKept: storeDraft(next) });
  }, []);
  /**
   * Drops the draft with this text. A newer one stays: the answer of a save can come after the
   * user left the page, came back and changed the text.
   */
  const dropDraft = useCallback((text: string) => {
    if (readDraft()?.text === text) {
      window.sessionStorage.removeItem(DRAFT_STORAGE_KEY);
    }
    setState((state) => (state.draft?.text === text ? { draft: null, isKept: true } : state));
  }, []);

  return { draft, dropDraft, isKept, setDraft };
}
