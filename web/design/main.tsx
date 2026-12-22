import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import ReactDOM from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { AppShell } from '../src/components/AppShell';
import { PageHeader } from '../src/components/ui/PageHeader';
import { ThemeProvider } from '../src/hooks/ThemeProvider';
import { codingRoutes } from '../src/pages/coding/codingRoutes';
import '../src/styles/globals.css';
import { answerWithoutServer, keepStorageInMemory } from './browser';
import { HistoryBridge } from './HistoryBridge';

answerWithoutServer();
keepStorageInMemory();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    <ThemeProvider>
      <MemoryRouter initialEntries={['/agents']}>
        <HistoryBridge />
        <Routes>
          <Route element={<AppShell />}>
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
  </QueryClientProvider>
);
