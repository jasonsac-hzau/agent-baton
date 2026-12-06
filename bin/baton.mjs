#!/usr/bin/env node
/**
 * CLI 启动器。
 * node:sqlite 的 ExperimentalWarning 不受 warning 事件控制，只能通过启动参数屏蔽，
 * 因此这里用 spawnSync 带 --disable-warning 重新进入真实入口。
 * stdio 继承保证输出与管道行为不变，退出码原样传递。
 */
import { spawnSync } from 'node:child_process';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const entry = join(here, '..', 'dist', 'src', 'cli', 'index.js');

const result = spawnSync(
  process.execPath,
  ['--disable-warning=ExperimentalWarning', entry, ...process.argv.slice(2)],
  { stdio: 'inherit' },
);

if (result.error !== undefined) {
  process.stderr.write(`启动失败：${result.error.message}\n`);
  process.exit(3);
}

process.exit(result.status ?? 1);
