import { createContext, useContext } from 'react';

export interface Notice {
  text: string;
  /** The ids of changes to bring back. */
  changes?: readonly string[];
  /** Or the id of a saved repair to undo. */
  repair?: string;
}

export const NoticeContext = createContext<(notice: Notice) => void>(() => undefined);

export const useNotice = () => useContext(NoticeContext);
