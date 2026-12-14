import { CLI_EXIT_CODE, type ErrorCode } from '../shared/codes.js';
import type { Failure } from '../domain/result.js';

/** 面向用户的固定文案。core 只返回错误码，不构造用户措辞 */
const USER_MESSAGES: Record<ErrorCode, string> = {
  BATON_E_USAGE: '参数不正确',
  BATON_E_AUTH: '鉴权失败',
  BATON_E_NOT_INITIALIZED: '当前目录不是 Baton 项目，请先执行 baton init',
  BATON_E_PROJECT_NOT_FOUND: '项目不存在',
  BATON_E_FACT_NOT_FOUND: '找不到该事实',
  BATON_E_STATE_INVALID: '当前状态不允许该操作',
  BATON_E_SCOPE_INVALID: '作用域参数不合法',
  BATON_E_CONFLICT_EXISTS: '同 key 已存在有效事实',
  BATON_E_DB_BUSY: '数据库被占用，请关闭其他 Baton 进程后重试',
  BATON_E_DB_CORRUPT: '数据库损坏或版本不兼容',
  BATON_E_ADAPTER_UNAVAILABLE: '目标工具不可用',
  BATON_E_ADAPTER_PROTOCOL: 'Adapter 协议版本不匹配',
  BATON_E_ADAPTER_TARGET: '未找到目标工具的输入框',
  BATON_E_ADAPTER_WRITE: '写入目标工具失败',
  BATON_E_STREAM_UNREADABLE: '会话文件不可读',
  BATON_E_STREAM_CURSOR_STALE: '游标已失效，请重新加载',
  BATON_E_FILE_STALE: '文件已被外部修改，请先重载',
  BATON_E_INTERNAL: '内部错误',
};

export function usageFailure(message: string): Failure {
  return { code: 'BATON_E_USAGE', message };
}

/** 输出错误并返回退出码，调用方直接 `return reportFailure(...)` */
export function reportFailure(failure: Failure, json: boolean): number {
  const hint = USER_MESSAGES[failure.code];
  if (json) {
    process.stdout.write(
      `${JSON.stringify({ error: { ...failure, hint } }, null, 2)}\n`,
    );
  } else {
    process.stderr.write(`错误 ${failure.code}：${hint}\n`);
    if (failure.message.length > 0 && failure.message !== hint) {
      process.stderr.write(`  ${failure.message}\n`);
    }
    if (failure.detail !== undefined) {
      process.stderr.write(`  ${JSON.stringify(failure.detail)}\n`);
    }
  }
  return CLI_EXIT_CODE[failure.code];
}
