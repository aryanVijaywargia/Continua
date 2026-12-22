import { stringifyExactJson } from '../../utils/exactJson';

/** One place where the arguments of a call and those of a recorded step differ. */
export interface ArgumentChange {
  /** A JSONPath of keys and array indexes, as policy `ignore_args` takes it: `$.title`. */
  path: string;
  /** The call's value; absent when only the recorded step has the path. */
  call?: unknown;
  /** The recorded value; absent when only the call has the path. */
  recorded?: unknown;
}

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
export function argumentDiff(call: unknown, recorded: unknown, path = '$'): ArgumentChange[] {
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
      return argumentDiff(call[key], recorded[key], next);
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
      return argumentDiff(call[index], recorded[index], next);
    }).flat();
  }
  return stringifyExactJson(call) === stringifyExactJson(recorded) ? [] : [{ path, call, recorded }];
}
