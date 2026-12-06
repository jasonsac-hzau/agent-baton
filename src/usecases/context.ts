import type { DbDriver } from '../db/driver.js';
import { systemClock, type Clock } from '../domain/clock.js';
import { createUlid } from '../domain/ids.js';

export interface UseCaseContext {
  readonly db: DbDriver;
  readonly clock: Clock;
  readonly newId: () => string;
}

export interface ContextOptions {
  readonly clock?: Clock;
  readonly newId?: () => string;
}

/** 依赖注入点：时钟与 id 生成可替换，便于测试确定性与并发场景模拟 */
export function createContext(db: DbDriver, options: ContextOptions = {}): UseCaseContext {
  return {
    db,
    clock: options.clock ?? systemClock,
    newId: options.newId ?? createUlid,
  };
}
