import { ApiError, type PolicyProblem, type PolicyWarning } from '../../api/client';
import { JsonSyntaxError, lineAt, rangeOfPlace, readRawJson, type RawJson } from '../../utils/rawJson';

/** A problem or a warning, and the line of the checked text that it is about. */
export interface Finding {
  tone: 'error' | 'warning';
  message: string;
  /** Such as servers.github.tools[0].verdict. Empty for the text as a whole. */
  place: string;
  /** The names in the match of the rule that has the place. */
  tools?: string;
  line: number;
}

/** The places of the text. A text that is not JSON has none. */
function readPlaces(text: string): RawJson['places'] {
  try {
    return readRawJson(text).places;
  } catch {
    return new Map();
  }
}

/** The match of the rule that has the place, such as "merge_pull_request". */
function toolsOfRule(text: string, places: RawJson['places'], place: string): string | undefined {
  const rule = /^.*?\.tools\[\d+\]/.exec(place)?.[0];
  const match = rule === undefined ? undefined : places.get(`${rule}.match`);
  if (!match) {
    return undefined;
  }
  const value: unknown = JSON.parse(text.slice(match.valueStart, match.end));
  return typeof value === 'string' ? value : undefined;
}

function toFindings(
  text: string,
  found: Array<Pick<Finding, 'message' | 'place' | 'tone'>>
): Finding[] {
  const places = readPlaces(text);
  return found
    .map((finding) => ({
      ...finding,
      tools: toolsOfRule(text, places, finding.place),
      line: lineAt(text, rangeOfPlace(places, finding.place)?.start ?? 0),
    }))
    .sort((a, b) => a.line - b.line);
}

/** The warnings of the linter about a stored text. */
export function warningFindings(text: string, warnings: PolicyWarning[]): Finding[] {
  return toFindings(
    text,
    warnings.map(({ code, message, rule }) => ({
      // The engine cannot use this part of the stored document: calls fail.
      tone: code === 'invalid_policy' ? 'error' : 'warning',
      message,
      place: rule ?? '',
    }))
  );
}

/** The problems that stopped the save of the text. Empty when the error is about something else. */
export function problemFindings(text: string, error: unknown): Finding[] {
  if (error instanceof JsonSyntaxError) {
    const { message, offset } = error;
    return [{ tone: 'error', message, place: '', line: lineAt(text, offset) }];
  }
  if (error instanceof ApiError && error.code === 'invalid_policy') {
    const detail = error.detail as { problems: PolicyProblem[] } | undefined;
    return toFindings(
      text,
      (detail?.problems ?? []).map((problem) => ({ tone: 'error', ...problem }))
    );
  }
  return [];
}

/** The line of the text that has the place. */
export function lineOfPlace(text: string, place: string): number | undefined {
  const range = readPlaces(text).get(place);
  return range && lineAt(text, range.start);
}
