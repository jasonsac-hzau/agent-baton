import { describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { createUlid, isUlid } from '../src/domain/ids.js';

describe('ULID', () => {
  test('生成 26 字符且通过校验', () => {
    const id = createUlid();
    assert.equal(id.length, 26);
    assert.equal(isUlid(id), true);
  });

  test('同一毫秒内单调递增，字典序即创建序', () => {
    const time = 1_700_000_000_000;
    const first = createUlid(time);
    const second = createUlid(time);
    assert.equal(first < second, true);
  });

  test('跨毫秒时时间前缀递增', () => {
    const a = createUlid(1_700_000_000_000);
    const b = createUlid(1_700_000_001_000);
    assert.equal(a.slice(0, 10) < b.slice(0, 10), true);
  });

  test('非法字符串被识别', () => {
    assert.equal(isUlid('too-short'), false);
    assert.equal(isUlid('I'.repeat(26)), false);
  });
});
