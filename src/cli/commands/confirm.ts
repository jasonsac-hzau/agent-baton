import { confirmFact } from '../../usecases/confirm-fact.js';
import { asBoolean, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { printJson, printLine, statusLabel } from '../output.js';
import { closeRuntime, openProjectRuntime } from '../io.js';

export function runConfirm(args: readonly string[], cwd: string): number {
  const parsed = parseCommandArgs(args, { json: { type: 'boolean', default: false } }, true);
  if (parsed === null) return reportFailure(usageFailure('用法：baton confirm <id>'), false);

  const json = asBoolean(parsed.values.json);
  const id = parsed.positionals[0];
  if (id === undefined || id.trim().length === 0) {
    return reportFailure(usageFailure('用法：baton confirm <id>'), json);
  }

  const runtime = openProjectRuntime(cwd);
  if (!runtime.ok) return reportFailure(runtime.error, json);

  try {
    const result = confirmFact(runtime.data.ctx, id.trim());
    if (!result.ok) return reportFailure(result.error, json);

    if (json) {
      printJson(result.data);
    } else {
      printLine(`已确认 ${result.data.id}，状态 ${statusLabel(result.data.status)}`);
    }
    return 0;
  } finally {
    closeRuntime(runtime.data);
  }
}
