import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { startServer } from '../../server/index.js';
import { createChannelRegistry } from '../../channels/registry.js';
import { asBoolean, asString, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { printLine } from '../output.js';
import { findProjectRoot } from '../io.js';

const SERVE_USAGE = '用法：baton serve [--port 7788|0] [--json]';

/** 桌面壳用固定格式读取实际端口；不要改这一行，壳会解析它 */
const READY_PREFIX = 'BATON_READY port=';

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
  // 0 表示交给系统分配：桌面壳用它可以避免「固定端口被占 + token 不匹配」
  if (Number.isNaN(port) || port < 0 || port > 65535) {
    return reportFailure(usageFailure('--port 必须是 0–65535 的整数（0 表示自动分配）'), json);
  }

  // 控制台只读三个工具的会话，不依赖 board.db；没有 .baton 时用当前目录兜底。
  // 早期版本要求先 init，导致「克隆即无法启动」，已改为可选。
  const initialized = findProjectRoot(cwd);
  const projectRoot = initialized ?? resolve(cwd);

  const uiDir = resolveRepoPath('apps', 'ui');
  // 发送通道：需求已定为「全部退化为复制粘贴」，ACP 默认关闭。
  // BATON_ENABLE_ACP=1 才启用——它是将来做多智能体编排时的现成实验入口，
  // 代码保留在 src/channels/**（见 ADR-030），不在默认路径上。
  const channels = createChannelRegistry({
    cwd: projectRoot,
    enableAcp: process.env.BATON_ENABLE_ACP === '1',
    ...(process.env.BATON_ACP_COMMAND === undefined
      ? {}
      : { acpCommand: process.env.BATON_ACP_COMMAND }),
    ...(process.env.BATON_DSH_PORT === undefined
      ? {}
      : { dshPort: Number(process.env.BATON_DSH_PORT) }),
    ...(process.env.BATON_DSH_TOKEN === undefined
      ? {}
      : { dshToken: process.env.BATON_DSH_TOKEN }),
  });
  let running;
  try {
    const token = resolveToken();
    running = await startServer({
      port,
      projectRoot,
      uiDir,
      channels,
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

  // 机器可读行放在最前，壳只需要这一行；人类输出随后
  printLine(`${READY_PREFIX}${running.port}`);

  if (json) {
    printLine(JSON.stringify({ url: running.url, port: running.port }, null, 2));
  } else {
    printLine('Baton 控制台已启动');
    printLine(`  地址：${running.url}`);
    printLine(`  项目：${projectRoot}${initialized === null ? '（未初始化，作为默认工作区）' : ''}`);
    if (initialized === null) {
      printLine('  提示：用 baton workspace add <路径> 纳管更多工作区');
    }
    printLine('  按 Ctrl+C 停止');
  }

  // 桌面壳会传父进程 PID；壳被强杀时本进程会变成孤儿并长期占用端口，
  // 这里做一次轻量看护：父进程不存在即自行退出。
  const parentPid = Number.parseInt(process.env.BATON_PARENT_PID ?? '', 10);
  if (Number.isInteger(parentPid) && parentPid > 0) {
    const timer = setInterval(() => {
      try {
        process.kill(parentPid, 0);
      } catch {
        clearInterval(timer);
        void running.close().then(() => process.exit(0));
      }
    }, 10_000);
    timer.unref();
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
