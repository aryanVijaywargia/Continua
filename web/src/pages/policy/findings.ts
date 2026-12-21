import { ApiError, type PolicyProblem, type PolicyWarning } from '../../api/client';
import type { TextPart } from '../../utils/followText';
import { JsonSyntaxError, rangeOfPlace, readRawJson, type RawJson } from '../../utils/rawJson';

/** A problem or a warning, and the part of the checked text that it is about. */
export interface Finding {
  tone: 'error' | 'warning';
  message: string;
  /** Such as servers.github.tools[0].verdict. Empty for the text as a whole. */
  place: string;
  /** The names in the match of the rule that has the place. */
  tools?: string;
  target: Target;
}

/** Where something is in a text, and the rule that has it, or the part itself outside of a rule. */
export interface Target {
  offset: number;
  part: TextPart;
  isRule: boolean;
}

/** A finding with its line in the editor, or none when the user changed its rule. */
export type ShownFinding = Finding & { line: number | undefined };

/** The places of the text. A text that is not JSON has none. */
function readPlaces(text: string): RawJson['places'] {
  try {
    return readRawJson(text).places;
  } catch {
    return new Map();
  }
}

/** The place of the rule that has the place. The name of a server can contain ".tools[0]" too. */
function placeOfRule(places: RawJson['places'], place: string): string | undefined {
  return Array.from(place.matchAll(/\.tools\[\d+\]/g), (match) =>
    place.slice(0, match.index + match[0].length)
  ).find((candidate) => places.has(candidate));
}

function targetOf(places: RawJson['places'], place: string): Target {
  const range = rangeOfPlace(places, place) ?? { start: 0, end: 0 };
  const rule = placeOfRule(places, place);
  return {
    offset: range.start,
    part: rule === undefined ? range : places.get(rule)!,
    isRule: rule !== undefined,
  };
}

/** The match of the rule that has the place, such as "merge_pull_request". */
function toolsOfRule(text: string, places: RawJson['places'], place: string): string | undefined {
  const match = places.get(`${placeOfRule(places, place)}.match`);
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
      target: targetOf(places, finding.place),
    }))
    .sort((a, b) => a.target.offset - b.target.offset);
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
    const target = { offset, part: { start: offset, end: offset }, isRule: false };
    return [{ tone: 'error', message, place: '', target }];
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

/** The rule of the text that has the place. */
export function targetOfRule(text: string, place: string): Target | undefined {
  const places = readPlaces(text);
  return places.has(place) ? targetOf(places, place) : undefined;
}
