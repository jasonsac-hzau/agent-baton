import { ERROR_CODES } from '../shared/codes.js';
import { fail, ok, type Result } from '../domain/result.js';
import type { DbDriver } from './driver.js';
import { readSchemaVersion } from './driver.js';
import { SCHEMA_V1, SCHEMA_VERSION } from './schema.js';

export interface MigrationOutcome {
  readonly from: number;
  readonly to: number;
  readonly applied: boolean;
}

/**
 * 只向前迁移。版本落后则按序执行，全部在单事务内；
 * 已是最新则直接返回，保证幂等。
 */
export function migrate(db: DbDriver): Result<MigrationOutcome> {
  const from = readSchemaVersion(db);

  if (from > SCHEMA_VERSION) {
    return fail(
      ERROR_CODES.DB_CORRUPT,
      `数据库版本 ${from} 高于程序支持的 ${SCHEMA_VERSION}`,
      { from, supported: SCHEMA_VERSION },
    );
  }

  if (from === SCHEMA_VERSION) {
    return ok({ from, to: from, applied: false });
  }

  try {
    db.transaction(() => {
      if (from < 1) {
        db.exec(SCHEMA_V1);
      }
      db.exec(`PRAGMA user_version = ${SCHEMA_VERSION}`);
    });
  } catch (error) {
    return fail(ERROR_CODES.DB_CORRUPT, '数据库迁移失败', {
      from,
      to: SCHEMA_VERSION,
      reason: error instanceof Error ? error.message : 'unknown',
    });
  }

  return ok({ from, to: SCHEMA_VERSION, applied: true });
}
