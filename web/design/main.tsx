import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import ReactDOM from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { AppShell } from '../src/components/AppShell';
import { PageHeader } from '../src/components/ui/PageHeader';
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
    <CodingApiContext.Provider value={createSampleApi({ firstVisit: true })}>
      <ThemeProvider>
        <MemoryRouter initialEntries={['/agents']}>
          <HistoryBridge />
          <Routes>
            <Route
              element={
                <>
                  <p className="m-0 border-b border-line bg-code px-5 py-1.5 text-xs text-fg-2">
                    <strong className="font-semibold text-fg">Made-up data.</strong> These sessions,
                    repositories and numbers are invented to show the design.
                  </p>
                  <AppShell />
                </>
              }
            >
              {codingRoutes}
              <Route
                path="*"
                element={
                  <PageHeader
                    title="This page stays as it is today"
                    description="The design has only the pages under “Coding agents”."
                  />
                }
              />
            </Route>
          </Routes>
        </MemoryRouter>
      </ThemeProvider>
    </CodingApiContext.Provider>
  </QueryClientProvider>
);
