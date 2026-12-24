/** The sign of each section, the same in the menu and at the top of its page. */

import {
  BookOpen,
  FlaskConical,
  Home,
  Lightbulb,
  Link2,
  List,
  Plug,
  SlidersHorizontal,
  type LucideIcon,
} from 'lucide-react';

export type SectionId =
  | 'home'
  | 'sessions'
  | 'skills'
  | 'tools'
  | 'evals'
  | 'suggestions'
  | 'connect'
  | 'settings';

export const SECTION_ICONS: Record<SectionId, LucideIcon> = {
  home: Home,
  sessions: List,
  skills: BookOpen,
  tools: Plug,
  evals: FlaskConical,
  suggestions: Lightbulb,
  connect: Link2,
  settings: SlidersHorizontal,
};
