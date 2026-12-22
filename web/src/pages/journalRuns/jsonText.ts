import { parseExactJson } from '../../utils/exactJson';
import { indentedJson } from '../../utils/safeJson';

/** The JSON value of text, or undefined when it is not JSON. */
export function parseJson(text: string): { value: unknown } | undefined {
  try {
    return { value: parseExactJson(text) };
  } catch {
    return undefined;
  }
}

/** The value as indented JSON text, for a field that edits it. */
export function formatJson(value: unknown): string {
  return value === undefined ? '' : indentedJson(value);
}
