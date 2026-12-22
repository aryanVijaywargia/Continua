import { createContext, useContext } from 'react';
import { codingServerApi, type CodingApi } from '../../api/coding';

/** Where the coding agents pages read their data. Tests and the design put made-up data here. */
export const CodingApiContext = createContext<CodingApi>(codingServerApi);

export const useCodingApi = () => useContext(CodingApiContext);
