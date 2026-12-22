import { Route } from 'react-router-dom';
import { CodingLayout } from './CodingLayout';
import { CodingSessionsPage } from './CodingSessionsPage';
import { ExtensionsPage } from './ExtensionsPage';
import { DraftPage } from './findings/DraftPage';
import { FindingPage } from './findings/FindingPage';
import { FindingsPage } from './findings/FindingsPage';
import { ReaderPage } from './ReaderPage';
import { CodingSessionPage } from './session/CodingSessionPage';

/** The routes of the coding agents section, for a place under the console frame. */
export const codingRoutes = (
  <Route path="/agents" element={<CodingLayout />}>
    <Route index element={<CodingSessionsPage />} />
    <Route path="sessions/:id" element={<CodingSessionPage />} />
    <Route path="findings" element={<FindingsPage />} />
    <Route path="findings/:id" element={<FindingPage />} />
    <Route path="findings/:id/skill" element={<DraftPage kind="skill" />} />
    <Route path="findings/:id/eval" element={<DraftPage kind="eval" />} />
    <Route path="extensions" element={<ExtensionsPage />} />
    <Route path="reader" element={<ReaderPage />} />
  </Route>
);
