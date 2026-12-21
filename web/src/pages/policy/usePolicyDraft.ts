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

/**
 * The draft of the policy. The browser tab keeps it, so it is there again after the user opens
 * another page, reloads, or enters a new access token.
 */
export function usePolicyDraft(): [PolicyDraft | null, (draft: PolicyDraft | null) => void] {
  const [draft, setDraft] = useState(readDraft);
  const storeDraft = useCallback((next: PolicyDraft | null) => {
    setDraft(next);
    if (!next) {
      window.sessionStorage.removeItem(DRAFT_STORAGE_KEY);
      return;
    }
    try {
      window.sessionStorage.setItem(DRAFT_STORAGE_KEY, JSON.stringify(next));
    } catch {
      // The text is over the quota of the tab. An older draft must not come back for it.
      window.sessionStorage.removeItem(DRAFT_STORAGE_KEY);
    }
  }, []);
  return [draft, storeDraft];
}
