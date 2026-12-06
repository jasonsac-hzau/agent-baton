import { retractFact } from '../../usecases/retract-fact.js';
import { asBoolean, asString, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { printJson, printLine, statusLabel } from '../output.js';
import { closeRuntime, openProjectRuntime } from '../io.js';

const RETRACT_USAGE = '用法：baton retract <id> [--reason "<原因>"]';

export function runRetract(args: readonly string[], cwd: string): number {
  const parsed = parseCommandArgs(
    args,
    {
      json: { type: 'boolean', default: false },
      reason: { type: 'string' },
    },
    true,
  );
  if (parsed === null) return reportFailure(usageFailure(RETRACT_USAGE), false);

  const json = asBoolean(parsed.values.json);
  const id = parsed.positionals[0];
  if (id === undefined || id.trim().length === 0) {
    return reportFailure(usageFailure(RETRACT_USAGE), json);
  }

  const runtime = openProjectRuntime(cwd);
  if (!runtime.ok) return reportFailure(runtime.error, json);

  try {
    const reason = asString(parsed.values.reason);
    const result = retractFact(
      runtime.data.ctx,
      id.trim(),
      ...(reason !== undefined ? [reason] : []),
    );
    if (!result.ok) return reportFailure(result.error, json);

    if (json) {
      printJson(result.data);
    } else {
      printLine(`已撤销 ${result.data.id}，状态 ${statusLabel(result.data.status)}`);
    }
    return 0;
  } finally {
    closeRuntime(runtime.data);
  }
}
