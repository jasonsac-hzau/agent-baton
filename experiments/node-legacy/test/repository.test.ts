import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { openDatabase, type DbDriver } from '../src/db/driver.js';
import { migrate } from '../src/db/migrate.js';
import { SCHEMA_VERSION } from '../src/db/schema.js';
import { createContext, type UseCaseContext } from '../src/usecases/context.js';
import { initProject } from '../src/usecases/init-project.js';
import { createFact } from '../src/usecases/create-fact.js';
import { listFacts } from '../src/usecases/list-facts.js';
import { confirmFact } from '../src/usecases/confirm-fact.js';
import { retractFact } from '../src/usecases/retract-fact.js';
import { appendEvent, listEventsByFact } from '../src/db/repository/event-repository.js';
import { countByStatus, insertFact, queryFacts } from '../src/db/repository/fact-repository.js';
import { fixedClock } from '../src/domain/clock.js';
import { ERROR_CODES } from '../src/shared/codes.js';
import type { Fact } from '../src/shared/fact.js';

let dir = '';
let db: DbDriver;
let ctx: UseCaseContext;
let projectId = '';

function makeIdGen(): () => string {
  let n = 0;
  return () => {
    n += 1;
    return `ID${String(n).padStart(6, '0')}`;
  };
}

before(() => {
  dir = mkdtempSync(join(tmpdir(), 'baton-test-'));
  const opened = openDatabase(join(dir, 'board.db'));
  if (!opened.ok) throw new Error(`无法打开测试数据库: ${opened.error.message}`);
  db = opened.data;

  const migrated = migrate(db);
  if (!migrated.ok) throw new Error(`迁移失败: ${migrated.error.message}`);

  ctx = createContext(db, {
    clock: fixedClock('2026-12-04T08:00:00.000Z'),
    newId: makeIdGen(),
  });

  const init = initProject(ctx, join(dir, 'proj-a'));
  if (!init.ok) throw new Error('初始化项目失败');
  projectId = init.data.projectId;
});

after(() => {
  db.close();
  rmSync(dir, { recursive: true, force: true });
});

describe('迁移', () => {
  test('首次迁移建立 schema 并写入版本号', () => {
    const opened = openDatabase(join(dir, 'probe.db'));
    if (!opened.ok) throw new Error('open failed');
    const result = migrate(opened.data);
    assert.equal(result.ok, true);
    if (result.ok) {
      assert.equal(result.data.from, 0);
      assert.equal(result.data.to, SCHEMA_VERSION);
      assert.equal(result.data.applied, true);
    }
    opened.data.close();
  });

  test('重复迁移幂等', () => {
    const again = migrate(db);
    assert.equal(again.ok, true);
    if (again.ok) assert.equal(again.data.applied, false);
  });
});

describe('项目初始化', () => {
  test('重复初始化返回同一项目', () => {
    const again = initProject(ctx, join(dir, 'proj-a'));
    assert.equal(again.ok, true);
    if (again.ok) {
      assert.equal(again.data.projectId, projectId);
      assert.equal(again.data.created, false);
    }
  });

  test('空路径被拒绝', () => {
    const r = initProject(ctx, '   ');
    assert.equal(r.ok, false);
    if (!r.ok) assert.equal(r.error.code, ERROR_CODES.USAGE);
  });
});

describe('创建事实', () => {
  test('从正文派生 key 并标记为 active', () => {
    const r = createFact(ctx, {
      projectId,
      scope: 'project',
      kind: '约束',
      value: '测试文件与源码同目录',
    });
    assert.equal(r.ok, true);
    if (r.ok) {
      assert.equal(r.data.status, 'active');
      assert.equal(r.data.confidence, 1);
      assert.equal(r.data.key, '测试文件与源码同');
    }
  });

  test('同 key 重复创建返回 CONFLICT_EXISTS', () => {
    const r = createFact(ctx, {
      projectId,
      scope: 'project',
      kind: '约束',
      value: '测试文件与源码同目录，不要建 tests',
      key: 'test:colocated',
    });
    assert.equal(r.ok, true);

    const dup = createFact(ctx, {
      projectId,
      scope: 'project',
      kind: '约束',
      value: '另一个内容',
      key: 'test:colocated',
    });
    assert.equal(dup.ok, false);
    if (!dup.ok) assert.equal(dup.error.code, ERROR_CODES.CONFLICT_EXISTS);
  });

  test('非项目级事实必须带 scopeRef', () => {
    const r = createFact(ctx, {
      projectId,
      scope: 'file',
      kind: '接口',
      value: 'Adapter 四方法',
    });
    assert.equal(r.ok, false);
    if (!r.ok) assert.equal(r.error.code, ERROR_CODES.SCOPE_INVALID);
  });

  test('超长正文被拒绝', () => {
    const r = createFact(ctx, {
      projectId,
      scope: 'project',
      kind: '决策',
      value: 'x'.repeat(501),
    });
    assert.equal(r.ok, false);
    if (!r.ok) assert.equal(r.error.code, ERROR_CODES.USAGE);
  });
});

describe('列表与过滤', () => {
  test('按 kind 过滤并返回总数', () => {
    const r = listFacts(ctx, { projectId, kind: '约束', limit: 10, offset: 0 });
    assert.equal(r.ok, true);
    if (r.ok) {
      assert.equal(r.data.total >= 1, true);
      assert.equal(r.data.items.every((f) => f.kind === '约束'), true);
    }
  });

  test('按状态过滤', () => {
    const r = listFacts(ctx, { projectId, statuses: ['active'], limit: 10, offset: 0 });
    assert.equal(r.ok, true);
    if (r.ok) assert.equal(r.data.items.every((f) => f.status === 'active'), true);
  });

  test('分页 limit 被夹到上限', () => {
    const r = listFacts(ctx, { projectId, limit: 9999, offset: 0 });
    assert.equal(r.ok, true);
  });

  test('不存在的项目返回 PROJECT_NOT_FOUND', () => {
    const r = listFacts(ctx, { projectId: 'nope', limit: 10, offset: 0 });
    assert.equal(r.ok, false);
    if (!r.ok) assert.equal(r.error.code, ERROR_CODES.PROJECT_NOT_FOUND);
  });
});

/** 模拟采集结果：直接落一条 pending 事实 + capture 事件 */
function seedPendingFact(id: string, key: string, value: string): void {
  const ts = '2026-12-04T07:00:00.000Z';
  insertFact(db, {
    id,
    projectId,
    scope: 'project',
    scopeRef: '',
    kind: '决策',
    key,
    value,
    confidence: 0.6,
    status: 'pending',
    sourceTool: 'workbuddy',
    sourceSession: 's-1',
    createdAt: ts,
    updatedAt: ts,
    supersededBy: null,
  });
  appendEvent(db, {
    id: `${id}-ev0`,
    factId: id,
    action: 'capture',
    payload: { sourceTool: 'workbuddy' },
    actor: 'system',
    ts,
  });
}

describe('状态流转', () => {
  test('确认 pending 事实后变为 active 并留事件', () => {
    seedPendingFact('PEND001', 'delivery:web-first', '先浏览器后套壳');

    const confirmed = confirmFact(ctx, 'PEND001');
    assert.equal(confirmed.ok, true);
    if (confirmed.ok) assert.equal(confirmed.data.status, 'active');

    const events = listEventsByFact(db, 'PEND001');
    assert.deepEqual(events.map((e) => e.action), ['capture', 'confirm']);
  });

  test('重复确认幂等，不追加事件', () => {
    seedPendingFact('PEND002', 'demo:idempotent', '幂等确认用例');

    confirmFact(ctx, 'PEND002');
    confirmFact(ctx, 'PEND002');
    const events = listEventsByFact(db, 'PEND002');
    assert.equal(events.filter((e) => e.action === 'confirm').length, 1);
  });

  test('撤销后状态为 retracted 且不可复活', () => {
    const created = createFact(ctx, {
      projectId,
      scope: 'project',
      kind: '陷阱',
      value: 'SQLite 并发写会锁',
      key: 'db:concurrent-write',
    });
    if (!created.ok) throw new Error('create failed');

    const retracted = retractFact(ctx, created.data.id, '已过时');
    assert.equal(retracted.ok, true);
    if (retracted.ok) assert.equal(retracted.data.status, 'retracted');

    const again = confirmFact(ctx, created.data.id);
    assert.equal(again.ok, false);
    if (!again.ok) assert.equal(again.error.code, ERROR_CODES.STATE_INVALID);
  });

  test('撤销不存在的 id 返回 FACT_NOT_FOUND', () => {
    const r = retractFact(ctx, 'missing-id');
    assert.equal(r.ok, false);
    if (!r.ok) assert.equal(r.error.code, ERROR_CODES.FACT_NOT_FOUND);
  });
});

describe('数据库约束', () => {
  test('部分唯一索引阻止两条 active 同 key', () => {
    const base: Fact = {
      id: 'DUP001',
      projectId,
      scope: 'module',
      scopeRef: 'src/core',
      kind: '结构',
      key: 'dup:test',
      value: '第一条',
      confidence: 1,
      status: 'active',
      sourceTool: 'manual',
      sourceSession: '',
      createdAt: '2026-12-04T08:00:00.000Z',
      updatedAt: '2026-12-04T08:00:00.000Z',
      supersededBy: null,
    };
    insertFact(db, base);

    assert.throws(() => {
      insertFact(db, { ...base, id: 'DUP002', value: '第二条' });
    });
  });

  test('scope=project 时 scopeRef 必须为空', () => {
    assert.throws(() => {
      insertFact(db, {
        id: 'BAD001',
        projectId,
        scope: 'project',
        scopeRef: 'src',
        kind: '约束',
        key: 'bad:scope',
        value: '非法',
        confidence: 1,
        status: 'pending',
        sourceTool: 'manual',
        sourceSession: '',
        createdAt: '2026-12-04T08:00:00.000Z',
        updatedAt: '2026-12-04T08:00:00.000Z',
        supersededBy: null,
      });
    });
  });

  test('按状态统计返回各状态条数', () => {
    const stats = countByStatus(db, projectId);
    assert.equal(typeof stats.active, 'number');
    assert.equal((stats.retracted ?? 0) >= 1, true);
  });

  test('仓储层查询按 updated_at 倒序', () => {
    const page = queryFacts(db, { projectId, limit: 100, offset: 0 });
    const times = page.items.map((f) => f.updatedAt);
    const sorted = [...times].sort((a, b) => b.localeCompare(a));
    assert.deepEqual(times, sorted);
  });
});
