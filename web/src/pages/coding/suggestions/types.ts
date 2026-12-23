import { CircleAlert, Coins, Eraser, Lightbulb, Repeat, type LucideIcon } from 'lucide-react';
import type { Suggestion } from './useSuggestions';

export type SuggestionType = 'problem' | 'cost' | 'repeated' | 'clean_up' | 'other';

export const TYPES: Record<SuggestionType, { name: string; color: string; Icon: LucideIcon }> = {
  problem: { name: 'Problem', color: 'var(--alarm)', Icon: CircleAlert },
  cost: { name: 'Cost', color: 'var(--series-2)', Icon: Coins },
  repeated: { name: 'Repeated work', color: 'var(--series-1)', Icon: Repeat },
  clean_up: { name: 'Clean up', color: 'var(--series-3)', Icon: Eraser },
  other: { name: 'Worth a look', color: 'var(--series-rest)', Icon: Lightbulb },
};

const TYPE_OF: Partial<Record<Suggestion['claim']['kind'], SuggestionType>> = {
  unmarked_failures: 'problem',
  worked_instead: 'problem',
  said_passed: 'problem',
  long_sessions: 'cost',
  repeated: 'repeated',
  unused_extension: 'clean_up',
};

export const typeOf = ({ claim }: Suggestion) => TYPE_OF[claim.kind] ?? 'other';
