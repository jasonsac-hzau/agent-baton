import type { ErrorCode } from '../shared/codes.js';

export interface Failure {
  readonly code: ErrorCode;
  readonly message: string;
  readonly detail?: unknown;
}

export type Result<T> =
  | { readonly ok: true; readonly data: T }
  | { readonly ok: false; readonly error: Failure };

export function ok<T>(data: T): Result<T> {
  return { ok: true, data };
}

export function fail<T = never>(
  code: ErrorCode,
  message: string,
  detail?: unknown,
): Result<T> {
  const error: Failure = detail === undefined ? { code, message } : { code, message, detail };
  return { ok: false, error };
}

export function isOk<T>(r: Result<T>): r is { readonly ok: true; readonly data: T } {
  return r.ok;
}

export function unwrapOr<T>(r: Result<T>, fallback: T): T {
  return r.ok ? r.data : fallback;
}
