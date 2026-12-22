import { createContext } from 'react';

/** The place in the top bar for what the page puts there. A page without a bar has none. */
export const BarPlaceContext = createContext<HTMLElement | null>(null);
