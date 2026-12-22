import { Route, Routes } from 'react-router-dom';
import { AppShell } from '../components/AppShell';
import { CompareRunsPage } from './journalRuns/CompareRunsPage';
import { EngineHealthPage, EngineProjectionRepairRedirect } from './EngineHealthPage';
import { EngineRunsPage } from './EngineRunsPage';
import { InvestigateRoute } from './investigate/InvestigateRoute';
import { NotFoundPage } from './NotFoundPage';
import { OverviewPage } from './OverviewPage';
import { PolicyPage } from './PolicyPage';
import { SessionComparePage } from './SessionComparePage';
import { SessionDetailPage } from './SessionDetailPage';
import { SessionsPage } from './SessionsPage';
import { SettingsPage } from './SettingsPage';
import { TraceDetailPage } from './TraceDetailPage';
import { TracesPage } from './TracesPage';

/** The pages about traces and the engine, in one file of their own. */
export function ConsoleRoutes() {
  return (
    <Routes>
      <Route element={<AppShell />}>
        <Route path="/dashboard" element={<OverviewPage />} />
        <Route path="/traces" element={<TracesPage />} />
        <Route path="/engine/runs" element={<EngineRunsPage />} />
        <Route path="/engine/runs/compare" element={<CompareRunsPage />} />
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
  );
}
