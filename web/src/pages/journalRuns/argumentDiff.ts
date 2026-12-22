import { compactJson } from '../../utils/compactJson';

/** One place where the arguments of a call and those of a recorded step differ. */
export interface ArgumentChange {
  /** A JSONPath of keys and array indexes, as policy `ignore_args` takes it: `$.title`. */
  path: string;
  /** The call's value; absent when only the recorded step has the path. */
  call?: unknown;
  /** The recorded value; absent when only the call has the path. */
  recorded?: unknown;
}

/** Deeper values compare as a whole, because a call for each level would crash the page. */
const MAX_DEPTH = 200;
const PLAIN_KEY = /^[A-Za-z_][A-Za-z0-9_]*$/;

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function childPath(path: string, key: string): string {
  return PLAIN_KEY.test(key) ? `${path}.${key}` : `${path}[${JSON.stringify(key)}]`;
}

/**
 * The paths where `call` and `recorded` differ, in document order: objects and arrays are
 * compared member by member, and any other value as a whole.
 */
export function argumentDiff(call: unknown, recorded: unknown): ArgumentChange[] {
  return diffAt('$', 0, call, recorded);
}

function diffAt(path: string, depth: number, call: unknown, recorded: unknown): ArgumentChange[] {
  if (depth === MAX_DEPTH) {
    return diffWhole(path, call, recorded);
  }
  if (isObject(call) && isObject(recorded)) {
    const keys = [...Object.keys(call), ...Object.keys(recorded).filter((key) => !(key in call))];
    return keys.flatMap((key) => {
      const next = childPath(path, key);
      if (!(key in recorded)) {
        return [{ path: next, call: call[key] }];
      }
      if (!(key in call)) {
        return [{ path: next, recorded: recorded[key] }];
      }
      return diffAt(next, depth + 1, call[key], recorded[key]);
    });
  }
  if (Array.isArray(call) && Array.isArray(recorded)) {
    return Array.from({ length: Math.max(call.length, recorded.length) }, (_, index) => {
      const next = `${path}[${index}]`;
      if (index >= recorded.length) {
        return [{ path: next, call: call[index] }];
      }
      if (index >= call.length) {
        return [{ path: next, recorded: recorded[index] }];
      }
      return diffAt(next, depth + 1, call[index], recorded[index]);
    }).flat();
  }
  return diffWhole(path, call, recorded);
}

function diffWhole(path: string, call: unknown, recorded: unknown): ArgumentChange[] {
  return compactJson(call) === compactJson(recorded) ? [] : [{ path, call, recorded }];
}
