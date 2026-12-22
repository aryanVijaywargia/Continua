import { createContext, useContext } from 'react';
import type { CodingApi } from '../../api/coding';
import { createSampleApi } from './fixture/sampleApi';

/**
 * Where the coding agents pages read their data. Until the server answers `/api/coding`,
 * this is made-up data, and it starts at the first visit.
 */
export const CodingApiContext = createContext<CodingApi>(createSampleApi({ firstVisit: true }));

export const useCodingApi = () => useContext(CodingApiContext);
