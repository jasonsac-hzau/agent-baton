import { watchWorkBuddy } from '../../adapters/workbuddy/adapter.js';
import type { ParseStats } from '../../adapters/workbuddy/parser.js';
import { asBoolean, asString, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { formatEventLine, printJson, printLine } from '../output.js';
import { findProjectRoot } from '../io.js';
import { collapseEvents, totalRepeats } from '../../domain/collapse.js';

const STREAM_USAGE =
  '用法：baton stream [--limit 50] [--stats] [--with-dec] [--session <路径>] [--json]';

const KIND_ORDER = ['mod', 'cmd', 'read', 'dec', 'ask', 'reply', 'fact'] as const;

function printStats(stats: ParseStats, sessionPath: string): void {
  printLine(`会话文件：${sessionPath}`);
  printLine(
    `总行数 ${stats.totalLines}｜可解析 ${stats.parsed}｜丢弃 ${stats.dropped}｜JSON 失败 ${stats.failedJson}`,
  );

  const kindLines = KIND_ORDER.filter((k) => (stats.byKind[k] ?? 0) > 0)
    .map((k) => `${k} ${stats.byKind[k] ?? 0}`)
    .join('  ');
  if (kindLines.length > 0) printLine(`事件构成：${kindLines}`);

  const reasons = Object.entries(stats.dropReasons).sort((a, b) => b[1] - a[1]);
  if (reasons.length > 0) {
    printLine('丢弃原因：');
    for (const [reason, count] of reasons) printLine(`  ${reason}  ${count}`);
  }
}

export async function runStream(args: readonly string[], cwd: string): Promise<number> {
  const parsed = parseCommandArgs(
    args,
    {
      json: { type: 'boolean', default: false },
      agent: { type: 'string', default: 'workbuddy' },
      limit: { type: 'string', default: '50' },
      stats: { type: 'boolean', default: false },
      'with-dec': { type: 'boolean', default: false },
      session: { type: 'string' },
    },
    false,
  );
  if (parsed === null) return reportFailure(usageFailure(STREAM_USAGE), false);

  const json = asBoolean(parsed.values.json);
  const agent = asString(parsed.values.agent) ?? 'workbuddy';
  if (agent !== 'workbuddy') {
    return reportFailure(usageFailure(`暂只支持 workbuddy，收到：${agent}`), json);
  }

  const limitText = asString(parsed.values.limit) ?? '50';
  const limit = Number.parseInt(limitText, 10);
  if (Number.isNaN(limit) || limit < 1) {
    return reportFailure(usageFailure('--limit 必须是正整数'), json);
  }

  const rootPath = findProjectRoot(cwd);
  if (rootPath === null) {
    return reportFailure(
      { code: 'BATON_E_NOT_INITIALIZED', message: '当前目录未找到 .baton/board.db' },
      json,
    );
  }

  const sessionPath = asString(parsed.values.session);
  const result = await watchWorkBuddy(rootPath, {
    limit,
    includeDecisions: asBoolean(parsed.values['with-dec']),
    ...(sessionPath !== undefined ? { sessionPath } : {}),
  });

  if (result === null) {
    return reportFailure(
      {
        code: 'BATON_E_STREAM_UNREADABLE',
        message: '未找到该项目的会话文件',
        detail: { rootPath },
      },
      json,
    );
  }

  if (json) {
    printJson({
      session: result.events[0]?.session ?? '',
      sessionPath: result.sessionPath,
      events: result.events,
      stats: result.stats,
    });
    return 0;
  }

  if (asBoolean(parsed.values.stats)) {
    printStats(result.stats, result.sessionPath);
    return 0;
  }

  if (result.events.length === 0) {
    printLine('没有可展示的事件');
    printStats(result.stats, result.sessionPath);
    return 0;
  }

  const collapsed = collapseEvents(result.events);
  for (const item of collapsed) printLine(formatEventLine(item.event, item.repeat));
  printLine('');
  printLine(
    `显示 ${collapsed.length} 条（原始 ${totalRepeats(collapsed)} 条，已合并同一文件的连续修改）｜解析 ${result.stats.parsed} / 总行 ${result.stats.totalLines}`,
  );
  return 0;
}
