import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import ReactDOM from 'react-dom/client';
import { Link, MemoryRouter, Route, Routes } from 'react-router-dom';
import { ThemeProvider } from '../src/hooks/ThemeProvider';
import { CodingApiContext } from '../src/pages/coding/CodingApiContext';
import { codingRoutes } from '../src/pages/coding/codingRoutes';
import { OneSetupContext } from '../src/pages/coding/oneSetup/store';
import { createSampleApi } from '../src/pages/coding/fixture/sampleApi';
import '../src/styles/globals.css';
import { answerWithoutServer, keepStorageInMemory } from './browser';
import { HistoryBridge } from './HistoryBridge';

answerWithoutServer();
keepStorageInMemory();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    <CodingApiContext.Provider
      value={createSampleApi({
        withCopy: true,
        manySkills: true,
        fullSetup: true,
        helper: 'ready',
      })}
    >
      <OneSetupContext.Provider value={true}>
        <ThemeProvider>
          <MemoryRouter initialEntries={['/agents/suggestions']}>
            <HistoryBridge />
            <p className="m-0 bg-[#f5b301] px-5 py-2 text-center text-[14px] font-bold text-black">
              MADE-UP DATA. These projects, rules, skills and numbers are invented. Nothing is
              saved.
            </p>
            <p className="pointer-events-none fixed bottom-3 right-3 z-[90] max-md:left-3 max-md:right-auto m-0 rounded-[6px] bg-[#f5b301] px-2.5 py-1 text-[12px] font-bold text-black shadow-lg">
              Made-up data
            </p>
            <Routes>
              <Route path="/agents">{codingRoutes}</Route>
              <Route
                path="*"
                element={
                  <p className="px-6 py-8 text-sm text-fg">
                    This page stays as it is today. The design has only the coding agents.{' '}
                    <Link to="/agents" className="font-semibold text-accent hover:underline">
                      Back to the coding agents
                    </Link>
                  </p>
                }
              />
            </Routes>
          </MemoryRouter>
        </ThemeProvider>
      </OneSetupContext.Provider>
    </CodingApiContext.Provider>
  </QueryClientProvider>
);
