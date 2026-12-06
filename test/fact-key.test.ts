import { describe, test } from 'node:test';
import assert from 'node:assert/strict';
import {
  composeKey,
  deriveKeyFromValue,
  normalizeKey,
} from '../src/domain/fact-key.js';
import { MAX_KEY_LENGTH } from '../src/shared/fact.js';

describe('事实 key 生成', () => {
  test('连续空格与大小写被规范化', () => {
    assert.equal(normalizeKey('HTTP   Cache  Policy'), 'http-cache-policy');
  });

  test('首尾分隔符被去掉', () => {
    assert.equal(normalizeKey('  --foo--  '), 'foo');
  });

  test('中文字符保留，标点转连字符', () => {
    assert.equal(normalizeKey('测试，源码同目录'), '测试-源码同目录');
  });

  test('超长 key 被截断到上限', () => {
    const key = normalizeKey('a'.repeat(200));
    assert.equal(key.length, MAX_KEY_LENGTH);
  });

  test('从正文派生时取首个短句的前 8 个字符', () => {
    const key = deriveKeyFromValue('测试文件与源码同目录，不建 tests/ 目录');
    assert.equal(key, '测试文件与源码同');
  });

  test('空正文退化为 untitled，不产生空 key', () => {
    assert.equal(deriveKeyFromValue('   '), 'untitled');
    assert.equal(deriveKeyFromValue('，。；'), 'untitled');
  });

  test('组合式 key 用于约束类事实', () => {
    assert.equal(composeKey('DB', 'No ORM Helper'), 'db:no-orm-helper');
  });
});
