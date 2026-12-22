import { createContext, useContext } from 'react';
import type { CodingDecisionRequest } from '../../../api/coding';

/** Says what became of a decision, and offers to take it back, after its place in the list is gone. */
export type OnSaved = (decision: CodingDecisionRequest) => void;

export const SavedContext = createContext<OnSaved>(() => undefined);

export const useOnSaved = () => useContext(SavedContext);
