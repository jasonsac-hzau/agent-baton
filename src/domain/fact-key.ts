import { MAX_KEY_LENGTH } from '../shared/fact.js';

const SEPARATORS = /[\s，。、；：！？,.;!?"'“”‘’（）()[\]【】<>《》/\\|+*=~`]+/gu;
const SENTENCE_END = /[。；;，,]/u;
const MAX_DERIVED_CHARS = 8;

/**
 * 规范化 key：小写、分隔符折叠为单连字符、去首尾连字符、截断。
 * 半角冒号 `:` 视为层级分隔符予以保留，供 composeKey 组合使用。
 */
export function normalizeKey(raw: string): string {
  const cleaned = raw
    .trim()
    .toLowerCase()
    .replace(SEPARATORS, '-')
    .replace(/:{2,}/g, ':')
    .replace(/-{2,}/g, '-')
    .replace(/^[-:]+|[-:]+$/g, '');
  return cleaned.slice(0, MAX_KEY_LENGTH);
}

/**
 * 从事实正文派生 key：取首个短句的前 8 个字符。
 * 正文中的冒号不表达层级，统一折叠为连字符。
 */
export function deriveKeyFromValue(value: string): string {
  const firstSentence = value.split(SENTENCE_END)[0] ?? value;
  const head = Array.from(firstSentence.trim()).slice(0, MAX_DERIVED_CHARS).join('');
  const key = normalizeKey(head.replace(/:/gu, '-'));
  return key.length > 0 ? key : 'untitled';
}

/** 组合式 key：主体 + 属性，用于约束类事实。两侧各自规范化，分隔符保留 */
export function composeKey(subject: string, attribute: string): string {
  const composed = `${normalizeKey(subject)}:${normalizeKey(attribute)}`;
  return composed.slice(0, MAX_KEY_LENGTH);
}
