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
        withCopy: true,
        manySkills: true,
        fullSetup: true,
        twoSetups: true,
        helper: 'ready',
      })}
    >
      <ThemeProvider>
        <MemoryRouter initialEntries={['/agents/skills']}>
          <HistoryBridge />
          {/* Always in view, and it takes no room from the page, so that a page is as high as the real one. */}
          <p className="pointer-events-none fixed left-1/2 top-[400px] z-50 m-0 -translate-x-1/2 md:left-[148px] whitespace-nowrap rounded-full bg-[#f5b83d] px-3.5 py-1 text-[13px] font-semibold text-[#1c1400] shadow-lg max-md:bottom-3 max-md:top-auto">
            Made-up data, not yours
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
