import { Navigate, Route } from 'react-router-dom';
import { CodingSessionsPage } from './CodingSessionsPage';
import { ConnectPage } from './connect/ConnectPage';
import { EvalsPage } from './evals/EvalsPage';
import { DraftPage } from './findings/DraftPage';
import { FindingPage } from './findings/FindingPage';
import { CodingFrame } from './frame/CodingFrame';
import { HomePage } from './home/HomePage';
import { NotHere } from './NotHere';
import { OneSetupPage } from './oneSetup/OneSetupPage';
import { CodingSessionPage } from './session/CodingSessionPage';
import { CodingSettingsPage } from './settings/CodingSettingsPage';
import { SkillsPage } from './skills/SkillsPage';
import { SuggestionsPage } from './suggestions/SuggestionsPage';
import { ToolsPage } from './tools/ToolsPage';
import { PATHS } from './words';

/** The routes below `/agents`, the coding agents section, which has a frame of its own. */
export const codingRoutes = (
  <Route element={<CodingFrame />}>
    <Route index element={<HomePage />} />
    <Route path="sessions" element={<CodingSessionsPage />} />
    <Route path="sessions/:id" element={<CodingSessionPage />} />
    <Route path="skills/:name?" element={<SkillsPage />} />
    <Route path="tools" element={<ToolsPage />} />
    <Route path="evals" element={<EvalsPage />} />
    <Route path="suggestions" element={<SuggestionsPage />} />
    <Route path="suggestions/done" element={<SuggestionsPage />} />
    <Route path="suggestions/:id" element={<FindingPage />} />
    <Route path="suggestions/:id/skill" element={<DraftPage kind="skill" />} />
    <Route path="suggestions/:id/eval" element={<DraftPage kind="eval" />} />
    <Route path="one-setup/:project" element={<OneSetupPage />} />
    <Route path="clean-up" element={<Navigate replace to={PATHS.switchOff} />} />
    <Route path="changes" element={<Navigate replace to={PATHS.done} />} />
    <Route path="connect" element={<ConnectPage />} />
    <Route path="settings" element={<CodingSettingsPage />} />
    <Route
      path="*"
      element={
        <NotHere title="Page not found" linkLabel="Home" linkTo={PATHS.home}>
          The coding agents have no page at this address.
        </NotHere>
      }
    />
  </Route>
);
