import { parseArgs } from 'node:util';
import { FACT_KINDS, FACT_SCOPES, type FactKind, type FactScope } from '../shared/fact.js';

export interface ParsedArgs {
  readonly values: Record<string, string | boolean | undefined>;
  readonly positionals: string[];
}

/**
 * 包装 node:util.parseArgs，统一把解析异常转成可读信息。
 * 调用方拿到 null 时应返回用法错误（退出码 2）。
 */
export function parseCommandArgs(
  args: readonly string[],
  options: Record<string, { type: 'string' | 'boolean'; default?: string | boolean }>,
  allowPositionals: boolean,
): ParsedArgs | null {
  try {
    const parsed = parseArgs({
      args: [...args],
      allowPositionals,
      options,
      strict: true,
    });
    return { values: parsed.values, positionals: parsed.positionals };
  } catch {
    return null;
  }
}

export function asFactKind(value: string): FactKind | null {
  return (FACT_KINDS as readonly string[]).includes(value) ? (value as FactKind) : null;
}

export function asFactScope(value: string): FactScope | null {
  return (FACT_SCOPES as readonly string[]).includes(value) ? (value as FactScope) : null;
}

export function asBoolean(value: string | boolean | undefined): boolean {
  return value === true;
}

export function asString(value: string | boolean | undefined): string | undefined {
  return typeof value === 'string' ? value : undefined;
}
