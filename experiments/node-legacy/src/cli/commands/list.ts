import { listFacts } from '../../usecases/list-facts.js';
import { FACT_KINDS, FACT_STATUSES, type FactStatus } from '../../shared/fact.js';
import { asBoolean, asFactKind, asFactScope, asString, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { formatFactLine, formatListSummary, printJson, printLine, statusLabel } from '../output.js';
import { closeRuntime, openProjectRuntime } from '../io.js';

const LIST_USAGE = '用法：baton list [--status 有效,待确认] [--kind 约束] [--scope file --ref <路径>] [--query <词>] [--limit 50] [--json]';

function parseStatuses(raw: string | undefined): FactStatus[] | null {
  if (raw === undefined || raw.trim().length === 0) return null;
  const parts = raw.split(',').map((s) => s.trim()).filter((s) => s.length > 0);
  const resolved: FactStatus[] = [];
  for (const part of parts) {
    const byKey = (FACT_STATUSES as readonly string[]).includes(part)
      ? (part as FactStatus)
      : null;
    if (byKey !== null) {
      resolved.push(byKey);
      continue;
    }
    const byLabel = FACT_STATUSES.find((s) => statusLabel(s) === part);
    if (byLabel === undefined) return null;
    resolved.push(byLabel);
  }
  return resolved;
}

export function runList(args: readonly string[], cwd: string): number {
  const parsed = parseCommandArgs(
    args,
    {
      json: { type: 'boolean', default: false },
      status: { type: 'string' },
      kind: { type: 'string' },
      scope: { type: 'string' },
      ref: { type: 'string' },
      query: { type: 'string' },
      limit: { type: 'string', default: '50' },
    },
    false,
  );
  if (parsed === null) return reportFailure(usageFailure(LIST_USAGE), false);

  const json = asBoolean(parsed.values.json);
  const statusRaw = asString(parsed.values.status);
  const statuses = parseStatuses(statusRaw);
  if (statusRaw !== undefined && statuses === null) {
    return reportFailure(
      usageFailure(`--status 只能是 ${FACT_STATUSES.join(' / ')} 或其中文名`),
      json,
    );
  }

  const kindRaw = asString(parsed.values.kind);
  const kind = kindRaw === undefined ? undefined : asFactKind(kindRaw);
  if (kindRaw !== undefined && kind === null) {
    return reportFailure(usageFailure(`--kind 只能是 ${FACT_KINDS.join(' / ')}`), json);
  }

  const scopeRaw = asString(parsed.values.scope);
  const scope = scopeRaw === undefined ? undefined : asFactScope(scopeRaw);
  if (scopeRaw !== undefined && scope === null) {
    return reportFailure(usageFailure('--scope 只能是 project / module / file'), json);
  }

  const limitText = asString(parsed.values.limit) ?? '50';
  const limit = Number.parseInt(limitText, 10);
  if (Number.isNaN(limit) || limit < 1) {
    return reportFailure(usageFailure('--limit 必须是正整数'), json);
  }

  const runtime = openProjectRuntime(cwd);
  if (!runtime.ok) return reportFailure(runtime.error, json);

  try {
    const result = listFacts(runtime.data.ctx, {
      projectId: runtime.data.projectId,
      limit,
      offset: 0,
      ...(statuses !== null && statuses.length > 0 ? { statuses } : {}),
      ...(kind !== null && kind !== undefined ? { kind } : {}),
      ...(scope !== null && scope !== undefined ? { scope } : {}),
      ...(asString(parsed.values.ref) !== undefined
        ? { scopeRef: asString(parsed.values.ref) }
        : {}),
      ...(asString(parsed.values.query) !== undefined
        ? { query: asString(parsed.values.query) }
        : {}),
    });
    if (!result.ok) return reportFailure(result.error, json);

    if (json) {
      printJson({ items: result.data.items, total: result.data.total });
    } else if (result.data.items.length === 0) {
      printLine('没有匹配的事实');
    } else {
      for (const fact of result.data.items) printLine(formatFactLine(fact));
      printLine('');
      printLine(formatListSummary({ shown: result.data.items.length, total: result.data.total }));
    }
    return 0;
  } finally {
    closeRuntime(runtime.data);
  }
}
