import { createFact } from '../../usecases/create-fact.js';
import { FACT_KINDS, FACT_SCOPES } from '../../shared/fact.js';
import { asBoolean, asFactKind, asFactScope, asString, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { printJson, printLine, statusLabel } from '../output.js';
import { closeRuntime, openProjectRuntime } from '../io.js';

const ADD_USAGE = '用法：baton add "<事实内容>" [--kind 约束] [--scope project|module|file] [--ref <路径>] [--key <k>]';

export function runAdd(args: readonly string[], cwd: string): number {
  const parsed = parseCommandArgs(
    args,
    {
      json: { type: 'boolean', default: false },
      kind: { type: 'string', default: '约束' },
      scope: { type: 'string', default: 'project' },
      ref: { type: 'string' },
      key: { type: 'string' },
    },
    true,
  );
  if (parsed === null) return reportFailure(usageFailure(ADD_USAGE), false);

  const json = asBoolean(parsed.values.json);
  const value = parsed.positionals[0];
  if (value === undefined || value.trim().length === 0) {
    return reportFailure(usageFailure(ADD_USAGE), json);
  }

  const kind = asFactKind(asString(parsed.values.kind) ?? '约束');
  if (kind === null) {
    return reportFailure(usageFailure(`--kind 只能是 ${FACT_KINDS.join(' / ')}`), json);
  }

  const scope = asFactScope(asString(parsed.values.scope) ?? 'project');
  if (scope === null) {
    return reportFailure(usageFailure(`--scope 只能是 ${FACT_SCOPES.join(' / ')}`), json);
  }

  const scopeRef = asString(parsed.values.ref);
  const key = asString(parsed.values.key);

  const runtime = openProjectRuntime(cwd);
  if (!runtime.ok) return reportFailure(runtime.error, json);

  try {
    const created = createFact(runtime.data.ctx, {
      projectId: runtime.data.projectId,
      scope,
      kind,
      value,
      ...(scopeRef !== undefined ? { scopeRef } : {}),
      ...(key !== undefined ? { key } : {}),
    });
    if (!created.ok) return reportFailure(created.error, json);

    if (json) {
      printJson(created.data);
    } else {
      const fact = created.data;
      printLine(`已添加 ${fact.id}`);
      printLine(`  ${fact.kind} · ${statusLabel(fact.status)} · ${fact.value}`);
    }
    return 0;
  } finally {
    closeRuntime(runtime.data);
  }
}
