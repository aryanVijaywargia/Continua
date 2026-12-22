import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { lazy, Suspense, useState, type ComponentType } from 'react';
import { BrowserRouter, Routes, Route } from 'react-router-dom';
import { shouldRetryQuery } from './api/client';
import { AccessTokenGate } from './components/AccessTokenGate';
import { LoadErrorState } from './components/ui/PageState';
import { ThemeProvider } from './hooks/ThemeProvider';
import { StartPage } from './pages/coding/StartPage';

/** The pages of a file that loads when it is needed. An open tab asks in vain after an update. */
function lazyPages(load: () => Promise<ComponentType>) {
  return lazy(async () => ({ default: await load().catch(() => ReloadPage) }));
}

const loadCodingSection = async () => (await import('./pages/coding/CodingSection')).CodingSection;
const CodingSection = lazyPages(loadCodingSection);
const ConsoleRoutes = lazyPages(async () => (await import('./pages/ConsoleRoutes')).ConsoleRoutes);

// `/` mostly opens the coding agents, and does not have to wait for the answer to load them.
if (window.location.pathname === '/') loadCodingSection().catch(() => {}); // CodingSection says so.

function createQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: shouldRetryQuery } },
  });
}

export function App() {
  const [queryClient] = useState(createQueryClient);

  return (
    <QueryClientProvider client={queryClient}>
      <ThemeProvider>
        <BrowserRouter>
          <AccessTokenGate>
            <Suspense fallback={null}>
              <Routes>
                <Route path="/" element={<StartPage />} />
                <Route path="/agents/*" element={<CodingSection />} />
                <Route path="*" element={<ConsoleRoutes />} />
              </Routes>
            </Suspense>
          </AccessTokenGate>
        </BrowserRouter>
      </ThemeProvider>
    </QueryClientProvider>
  );
}

function ReloadPage() {
  return (
    <LoadErrorState onRetry={() => window.location.reload()}>
      This page could not load. Continua could have been updated or stopped since you opened it.
    </LoadErrorState>
  );
}
