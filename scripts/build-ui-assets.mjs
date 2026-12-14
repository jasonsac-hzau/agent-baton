#!/usr/bin/env node
/**
 * 把前端资源复制进 Go 包目录，供 //go:embed 打包。
 *
 * 为什么需要这一步：go:embed 只能引用**包目录之内**的文件，不能 `embed ../../apps/ui`。
 *
 * 为什么用 build tag 而不是「占位文件」：占位文件会随复制被覆盖，导致
 * `git status` 里反复出现一个变化的 index.html。改用 `-tags assets`：
 * 不带 tag 的普通 `go build` 走桩实现（空 FS，界面提示「未打包」），
 * 干净克隆可直接编译；正式打包时才要求这份复制结果存在。
 *
 * 复制目标 `apps/desktop-go/internal/assets/ui/` 被 .gitignore 忽略。
 */
import { cp, readdir, rm, stat } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '..');
const SOURCE = join(ROOT, 'apps', 'ui');
const TARGET = join(ROOT, 'apps', 'desktop-go', 'internal', 'assets', 'ui');

/** 复制目标被 .gitignore 忽略；只有 -tags assets 的构建才会嵌进二进制 */

async function main() {
  if (!existsSync(SOURCE)) {
    throw new Error(`找不到前端目录：${SOURCE}`);
  }

  await rm(TARGET, { recursive: true, force: true });
  await cp(SOURCE, TARGET, {
    recursive: true,
    filter: (src) => {
      // 不把开发期临时物带进二进制
      const rel = src.slice(SOURCE.length + 1);
      if (rel.startsWith('.git')) return false;
      if (rel.startsWith('dist')) return false;
      return true;
    },
  });

  const entries = await readdir(TARGET);
  const size = await dirSize(TARGET);
  console.log(`前端已复制到 internal/assets/ui（${entries.length} 个顶层条目，${(size / 1024).toFixed(0)} KB）`);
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
  console.error(`复制前端失败：${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
});
