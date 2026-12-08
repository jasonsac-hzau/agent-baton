#!/usr/bin/env node
import { runAdd } from './commands/add.js';
import { runConfirm } from './commands/confirm.js';
import { runInit } from './commands/init.js';
import { runList } from './commands/list.js';
import { runRetract } from './commands/retract.js';
import { runServe } from './commands/serve.js';
import { runStream } from './commands/stream.js';
import { runWorkspace } from './commands/workspace.js';

const USAGE = `baton — 跨 CLI 工具的项目事实同步层

用法：
  baton init                            在当前目录初始化 .baton/board.db
  baton add "<事实>" [选项]              添加一条事实（直接生效）
  baton list [选项]                      列出事实
  baton confirm <id>                    确认候选事实
  baton retract <id> [--reason "<原因>"] 撤销事实
  baton stream [--stats] [--limit 50]    查看工具会话的信息流
  baton serve [--port 7788]             启动本地控制台
  baton workspace [add|use|scan]        管理工作区（多目录并行）

add 选项：
  --kind   约束|决策|接口|结构|陷阱      默认 约束
  --scope  project|module|file          默认 project
  --ref    <路径>                        module / file 时必填
  --key    <k>                          不填则由正文派生

list 选项：
  --status <状态>[,...]                 有效|待确认|冲突|已取代|已撤销|过期
  --kind   <类型>
  --scope  <作用域>
  --ref    <路径>
  --query  <关键词>
  --limit  <条数>                       默认 50

通用选项：
  --json                                以 JSON 输出，便于脚本消费
  -h, --help                            显示本帮助
`;

async function main(argv: readonly string[]): Promise<number> {
  const [command, ...rest] = argv;

  if (
    command === undefined ||
    command === '--help' ||
    command === '-h' ||
    command === 'help'
  ) {
    process.stdout.write(USAGE);
    return 0;
  }

  const cwd = process.cwd();
  switch (command) {
    case 'init':
      return runInit(rest, cwd);
    case 'add':
      return runAdd(rest, cwd);
    case 'list':
      return runList(rest, cwd);
    case 'confirm':
      return runConfirm(rest, cwd);
    case 'retract':
      return runRetract(rest, cwd);
    case 'stream':
      return runStream(rest, cwd);
    case 'serve':
      return runServe(rest, cwd);
    case 'workspace':
      return runWorkspace(rest, cwd);
    default:
      process.stderr.write(`未知命令：${command}\n\n${USAGE}`);
      return 2;
  }
}

process.exitCode = await main(process.argv.slice(2));
