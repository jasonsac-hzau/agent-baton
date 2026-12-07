import { existsSync, readdirSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { fail, ok, type Result } from '../../domain/result.js';
import { ERROR_CODES } from '../../shared/codes.js';

/**
 * 定位 CodeBuddy CLI。
 *
 * 两种来源，优先级从高到低：
 * 1. npm 全局安装（`@tencent-ai/codebuddy-code`）—— 完整构建，带 TUI
 * 2. WorkBuddy 桌面端自带（`resources/app.asar.unpacked/cli/bin/codebuddy`）—— lite 构建，
 *    必须设 `CODEBUDDY_FORCE_LITE_WB_BUNDLE=1`，否则启动器会去找未打包的完整版并报 MODULE_NOT_FOUND
 *
 * 两者都只是 JS 入口，统一用当前 Node 进程拉起，避免 Windows 上 .cmd 需要 shell 的麻烦。
 */
export type CliKind = 'npm' | 'bundled';

export interface CliLocation {
  readonly kind: CliKind;
  /** 传给 spawn 的可执行文件，固定为当前 Node */
  readonly nodePath: string;
  /** CLI 的 JS 入口 */
  readonly scriptPath: string;
  /** 需要额外注入的环境变量 */
  readonly env: Record<string, string>;
}

const BUNDLED_RELATIVE = join('resources', 'app.asar.unpacked', 'cli', 'bin', 'codebuddy');

/** npm 全局目录：从可执行文件路径反推，避免依赖 shell 的 which */
function npmCandidates(): string[] {
  const out: string[] = [];
  const execDir = process.execPath.replace(/[\\/]node(\.exe)?$/iu, '');
  out.push(join(execDir, 'node_modules', '@tencent-ai', 'codebuddy-code', 'bin', 'codebuddy'));
  const appData = process.env.APPDATA;
  if (appData !== undefined) {
    out.push(join(appData, 'npm', 'node_modules', '@tencent-ai', 'codebuddy-code', 'bin', 'codebuddy'));
  }
  return out;
}

/** 桌面端安装目录：取版本号最大的那个 */
function bundledCandidates(): string[] {
  const local = process.env.LOCALAPPDATA;
  if (local === undefined) return [];
  const versionsDir = join(local, 'Programs', 'WorkBuddy', 'versions');
  if (!existsSync(versionsDir)) return [];

  const versions = readdirSync(versionsDir)
    .filter((name) => /^\d+\.\d+\.\d+$/u.test(name))
    .sort((a, b) => b.localeCompare(a, undefined, { numeric: true }));

  return versions.map((version) => join(versionsDir, version, BUNDLED_RELATIVE));
}

export function locateCli(): Result<CliLocation> {
  const nodePath = process.execPath;

  for (const candidate of npmCandidates()) {
    if (existsSync(candidate)) {
      return ok({ kind: 'npm', nodePath, scriptPath: resolve(candidate), env: {} });
    }
  }

  for (const candidate of bundledCandidates()) {
    if (!existsSync(candidate)) continue;
    // 只接受带 lite 产物的目录，否则拉起来必报 MODULE_NOT_FOUND
    const lite = join(candidate, '..', '..', 'dist', 'codebuddy-lite-wb.mjs');
    if (!existsSync(lite)) continue;
    return ok({
      kind: 'bundled',
      nodePath,
      scriptPath: resolve(candidate),
      env: { CODEBUDDY_FORCE_LITE_WB_BUNDLE: '1' },
    });
  }

  return fail(ERROR_CODES.ADAPTER_UNAVAILABLE, '未找到 CodeBuddy CLI（npm 版或 WorkBuddy 自带版）', {
    searched: [...npmCandidates(), ...bundledCandidates()],
  });
}

