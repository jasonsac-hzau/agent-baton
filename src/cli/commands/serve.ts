import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { startServer } from '../../server/index.js';
import { UiaAdapter } from '../../server/plugin.js';
import { asBoolean, asString, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { printLine } from '../output.js';
import { findProjectRoot } from '../io.js';

const SERVE_USAGE = '用法：baton serve [--port 7788] [--json]';

/** 从 dist/src/cli/commands 反推仓库根，再定位 apps/ui */
function resolveRepoPath(...segments: string[]): string {
  const here = dirname(fileURLToPath(import.meta.url));
  return join(here, '..', '..', '..', '..', ...segments);
}

/** token 可用 BATON_TOKEN 固定，便于重启用同一地址刷新已打开的窗口 */
function resolveToken(): string | undefined {
  const fixed = process.env.BATON_TOKEN;
  return fixed !== undefined && fixed.length > 0 ? fixed : undefined;
}

/** 适配器走系统 Python，可用 BATON_PYTHON 覆盖 */
function resolvePython(): string {
  return process.env.BATON_PYTHON ?? 'python';
}

export async function runServe(args: readonly string[], cwd: string): Promise<number> {
  const parsed = parseCommandArgs(
    args,
    {
      json: { type: 'boolean', default: false },
      port: { type: 'string', default: '7788' },
    },
    false,
  );
  if (parsed === null) return reportFailure(usageFailure(SERVE_USAGE), false);

  const json = asBoolean(parsed.values.json);
  const portText = asString(parsed.values.port) ?? '7788';
  const port = Number.parseInt(portText, 10);
  if (Number.isNaN(port) || port < 1 || port > 65535) {
    return reportFailure(usageFailure('--port 必须是 1–65535 的整数'), json);
  }

  const projectRoot = findProjectRoot(cwd);
  if (projectRoot === null) {
    return reportFailure(
      { code: 'BATON_E_NOT_INITIALIZED', message: '当前目录未找到 .baton/board.db' },
      json,
    );
  }

  const uiDir = resolveRepoPath('apps', 'ui');
  const adapter = new UiaAdapter(
    resolvePython(),
    resolveRepoPath('plugins', 'workbuddy-uia', 'main.py'),
  );
  let running;
  try {
    const token = resolveToken();
    running = await startServer({
      port,
      projectRoot,
      uiDir,
      adapter,
      ...(token === undefined ? {} : { token }),
    });
  } catch (error) {
    return reportFailure(
      {
        code: 'BATON_E_INTERNAL',
        message: error instanceof Error ? error.message : '启动失败',
      },
      json,
    );
  }

  if (json) {
    printLine(JSON.stringify({ url: running.url, port: running.port }, null, 2));
  } else {
    printLine('Baton 控制台已启动');
    printLine(`  地址：${running.url}`);
    printLine(`  项目：${projectRoot}`);
    printLine('  按 Ctrl+C 停止');
  }

  const shutdown = (): void => {
    void running.close().then(() => process.exit(0));
  };
  process.once('SIGINT', shutdown);
  process.once('SIGTERM', shutdown);

  // 常驻：serve 不返回退出码，由信号结束进程
  await new Promise<void>(() => undefined);
  return 0;
}
