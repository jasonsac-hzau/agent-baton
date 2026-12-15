#!/usr/bin/env node
/**
 * 前端构建 + 打包资源：把 TS 编译成 dist，再把 dist 复制进 Go 包目录供 //go:embed。
 *
 * 三步（缺一不可）：
 *   1. `tsc -p tsconfig.ui.json` 把 apps/ui/js 的 .ts 产出到 apps/ui/dist（逐文件 ESM）
 *   2. 把静态壳文件（index.html / style.css / vendor/）拷进 apps/ui/dist
 *   3. 把 apps/ui/dist 整份复制到 apps/desktop-go/internal/assets/ui（gitignore）
 *
 * 为什么需要第 3 步：go:embed 只能引用**包目录之内**的文件，不能 `embed ../../apps/ui`。
 * 为什么用 build tag 而不是占位文件：不带 `-tags assets` 的普通 `go build` 走桩实现
 * （界面提示「前端未打包」），干净克隆可直接编译；正式打包才要求这份复制结果存在。
 */
import { cp, readdir, rm, stat } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '..');
const UI = join(ROOT, 'apps', 'ui');
const DIST = join(UI, 'dist');
const TARGET = join(ROOT, 'apps', 'desktop-go', 'internal', 'assets', 'ui');
const TSC = join(ROOT, 'node_modules', 'typescript', 'bin', 'tsc');

/** 不属于编译产物、但要随 dist 一起发布的静态文件 */
const STATIC_FILES = ['index.html', 'style.css'];
const STATIC_DIRS = ['vendor', 'bindings'];

function runTypeScript() {
  if (!existsSync(TSC)) {
    throw new Error('找不到 TypeScript（node_modules/typescript）——先跑 npm install');
  }
  const result = spawnSync(process.execPath, [TSC, '-p', join(ROOT, 'tsconfig.ui.json')], {
    cwd: ROOT,
    stdio: 'inherit',
  });
  if (result.status !== 0) {
    throw new Error(`tsc 失败（退出码 ${String(result.status)}）`);
  }
}

async function copyStatic() {
  for (const file of STATIC_FILES) {
    const from = join(UI, file);
    if (!existsSync(from)) throw new Error(`缺少静态文件：${file}`);
    await cp(from, join(DIST, file));
  }
  for (const dir of STATIC_DIRS) {
    const from = join(UI, dir);
    if (!existsSync(from)) throw new Error(`缺少静态目录：${dir}`);
    await cp(from, join(DIST, dir), { recursive: true });
  }
}

async function main() {
  if (!existsSync(join(UI, 'js'))) {
    throw new Error(`找不到前端源码目录：${join(UI, 'js')}`);
  }

  // 每次全量重建 dist，避免已删除的源码文件留下过期产物
  await rm(DIST, { recursive: true, force: true });
  runTypeScript();
  await copyStatic();

  await rm(TARGET, { recursive: true, force: true });
  await cp(DIST, TARGET, { recursive: true });

  const entries = await readdir(TARGET);
  const size = await dirSize(TARGET);
  console.log(`前端已构建并复制到 internal/assets/ui（${entries.length} 个顶层条目，${(size / 1024).toFixed(0)} KB）`);
  console.log('该目录被 .gitignore 忽略；打包时用 `go build -tags assets` 才会嵌入。');
}

async function dirSize(dir) {
  let total = 0;
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) total += await dirSize(full);
    else total += (await stat(full)).size;
  }
  return total;
}

main().catch((error) => {
  console.error(`构建前端失败：${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
});
