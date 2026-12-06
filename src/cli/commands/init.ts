import { mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { openDatabase } from '../../db/driver.js';
import { migrate } from '../../db/migrate.js';
import { createContext } from '../../usecases/context.js';
import { initProject } from '../../usecases/init-project.js';
import { asBoolean, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { printJson, printLine } from '../output.js';
import { BATON_DIR_NAME, DB_FILE_NAME } from '../io.js';

/**
 * 在 cwd 创建 .baton/board.db 并注册项目。
 * 只创建 .baton 目录，不改动用户已有的其他文件（.gitignore 仅提示）。
 */
export function runInit(args: readonly string[], cwd: string): number {
  const parsed = parseCommandArgs(args, { json: { type: 'boolean', default: false } }, false);
  if (parsed === null) return reportFailure(usageFailure('参数解析失败'), false);
  const json = asBoolean(parsed.values.json);

  const batonDir = join(cwd, BATON_DIR_NAME);
  try {
    mkdirSync(batonDir, { recursive: true });
  } catch {
    return reportFailure(
      { code: 'BATON_E_INTERNAL', message: `无法创建目录 ${batonDir}` },
      json,
    );
  }

  const dbPath = join(batonDir, DB_FILE_NAME);
  const opened = openDatabase(dbPath);
  if (!opened.ok) return reportFailure(opened.error, json);

  const migrated = migrate(opened.data);
  if (!migrated.ok) {
    opened.data.close();
    return reportFailure(migrated.error, json);
  }

  const ctx = createContext(opened.data);
  const result = initProject(ctx, cwd);
  opened.data.close();

  if (!result.ok) return reportFailure(result.error, json);

  if (json) {
    printJson({ ...result.data, batonDir, dbPath });
    return 0;
  }

  printLine(
    result.data.created
      ? `已在 ${batonDir} 初始化项目`
      : `项目已存在，无需重复初始化：${result.data.rootPath}`,
  );
  printLine(`数据库：${dbPath}`);
  printLine('建议把 .baton/ 加入 .gitignore（baton 不会自动修改该文件）');
  printLine('下一步：baton add "测试文件与源码同目录"');
  return 0;
}
