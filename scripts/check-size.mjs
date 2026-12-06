#!/usr/bin/env node
/**
 * 行数与体量检查。阈值来自 docs/30-engineering/CONVENTIONS.md §3。
 * 只用 Node 内置模块，不引入第三方解析器。
 */
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';

const ROOT = process.cwd();
const RULES = {
  src: { maxLines: 300, maxExports: 15 },
  test: { maxLines: 400, maxExports: 0 },
};

function walk(dir, acc = []) {
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) walk(full, acc);
    else if (entry.endsWith('.ts')) acc.push(full);
  }
  return acc;
}

function countExports(text) {
  return (text.match(/^export\s+(?:async\s+)?(?:function|const|class|interface|type)\s/gm) ?? []).length;
}

const violations = [];
const files = [...walk(join(ROOT, 'src')), ...walk(join(ROOT, 'test'))];

for (const file of files) {
  const rel = relative(ROOT, file).split('\\').join('/');
  const text = readFileSync(file, 'utf8');
  const lines = text.split('\n').length;
  const rule = rel.startsWith('test/') ? RULES.test : RULES.src;

  if (lines > rule.maxLines) {
    violations.push(`${rel} 行数 ${lines} 超过上限 ${rule.maxLines}`);
  }

  if (rule.maxExports > 0) {
    const exports = countExports(text);
    if (exports > rule.maxExports) {
      violations.push(`${rel} 导出 ${exports} 个超过上限 ${rule.maxExports}`);
    }
  }
}

if (violations.length > 0) {
  console.error(`体量检查未通过（${violations.length} 项）：`);
  for (const v of violations) console.error(`  - ${v}`);
  process.exit(1);
}

console.log(`体量检查通过：${files.length} 个文件均在阈值内`);
