import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import ReactDOM from 'react-dom/client';
import { Link, MemoryRouter, Route, Routes } from 'react-router-dom';
import { ThemeProvider } from '../src/hooks/ThemeProvider';
import { CodingApiContext } from '../src/pages/coding/CodingApiContext';
import { codingRoutes } from '../src/pages/coding/codingRoutes';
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
        firstVisit: true,
        withCopy: true,
        manySkills: true,
        fullSetup: true,
        helper: 'ready',
      })}
    >
      <ThemeProvider>
        <MemoryRouter initialEntries={['/agents']}>
          <HistoryBridge />
          <p className="m-0 border-b border-line bg-code px-5 py-1.5 text-xs text-fg-2">
            <strong className="font-semibold text-fg">Made-up data.</strong> These sessions,
            projects and numbers are invented to show the design.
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
    </CodingApiContext.Provider>
  </QueryClientProvider>
);
