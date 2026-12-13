/**
 * Prism 1.30 的最小类型声明。
 *
 * Prism 以普通 <script> 加载、挂在 window 上（不用 import），所以只能用全局声明。
 * 只声明本项目实际用到的三个成员，其余保持 unknown——补全整份 Prism 类型没有收益，
 * 而 `any` 会让 highlight.js 里真正的错误（语言键拼错、返回值当字符串用）失去检查。
 */

interface PrismGrammar {
  readonly [key: string]: unknown;
}

interface PrismStatic {
  readonly languages: Record<string, PrismGrammar>;
  /** 返回 token 树：字符串 | { type, content }（content 可嵌套数组） */
  tokenize(text: string, grammar?: PrismGrammar): unknown[];
  /** 直接返回 HTML 字符串（Prism 自己转义） */
  highlight(text: string, grammar: PrismGrammar, language: string): string;
}

interface Window {
  Prism?: PrismStatic;
}
