import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useState } from 'react';
import { BrowserRouter, Navigate, Routes, Route } from 'react-router-dom';
import { TracesPage } from './pages/TracesPage';
import { TraceDetailPage } from './pages/TraceDetailPage';
import { EngineRunsPage } from './pages/EngineRunsPage';
import { CompareRunsPage } from './pages/journalRuns/CompareRunsPage';
import { SessionsPage } from './pages/SessionsPage';
import { SessionDetailPage } from './pages/SessionDetailPage';
import { SessionComparePage } from './pages/SessionComparePage';
import { InvestigateRoute } from './pages/investigate/InvestigateRoute';
import { ApprovalsPage } from './pages/ApprovalsPage';
import { PolicyPage } from './pages/PolicyPage';
import { SettingsPage } from './pages/SettingsPage';
import { EngineHealthPage, EngineProjectionRepairRedirect } from './pages/EngineHealthPage';
import { ThemeProvider } from './hooks/ThemeProvider';
import { AccessTokenGate } from './components/AccessTokenGate';
import { AppShell } from './components/AppShell';
import { OverviewPage } from './pages/OverviewPage';
import { NotFoundPage } from './pages/NotFoundPage';
import { shouldRetryQuery } from './api/client';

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
            <Routes>
              <Route path="/" element={<Navigate to="/traces" replace />} />
              <Route element={<AppShell />}>
                <Route path="/dashboard" element={<OverviewPage />} />
                <Route path="/traces" element={<TracesPage />} />
                <Route path="/engine/runs" element={<EngineRunsPage />} />
                <Route path="/engine/runs/compare" element={<CompareRunsPage />} />
                <Route path="/approvals" element={<ApprovalsPage />} />
                <Route path="/engine/policy" element={<PolicyPage />} />
                <Route path="/traces/:id" element={<TraceDetailPage />} />
                <Route path="/sessions" element={<SessionsPage />} />
                <Route path="/sessions/:id" element={<SessionDetailPage />} />
                <Route path="/sessions/:id/compare" element={<SessionComparePage />} />
                <Route path="/investigate/:threadId?" element={<InvestigateRoute />} />
                <Route path="/settings" element={<SettingsPage />} />
                <Route path="/tools/engine-projections" element={<EngineProjectionRepairRedirect />} />
                <Route path="/tools/engine-health" element={<EngineHealthPage />} />
                <Route path="*" element={<NotFoundPage />} />
              </Route>
            </Routes>
          </AccessTokenGate>
        </BrowserRouter>
      </ThemeProvider>
    </QueryClientProvider>
  );
}
