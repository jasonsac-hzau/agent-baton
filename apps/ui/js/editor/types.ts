/**
 * 编辑器内核共享类型：模型层与 DOM 层都引用这里，避免各处重复声明「位置」「选区」。
 */

/** 文档位置：line 是 0 起文档行号，ch 是 UTF-16 码元偏移（与 String.slice 一致） */
export interface Pos {
  line: number;
  ch: number;
}

/** 模型层选区：anchor 是起点、head 是活动端（反向选择时 anchor 在后） */
export interface Selection {
  anchor: Pos;
  head: Pos;
}

/** 光标（折叠选区）位置：由 getCaret 返回 */
export interface Caret {
  line: number;
  offset: number;
}

/** 语法 token：Prism 的扁平化片段 */
export interface Token {
  text: string;
  cls: string | null;
}

/** 按行切分的 token 表：tokens[行号] = 该行的 token 列表 */
export type TokenLine = Token[];

/** 折叠区间：start 行可见，start+1..end 隐藏 */
export interface Fold {
  start: number;
  end: number;
}

/** 行级撤销事务（EDITOR-CORE §5） */
export interface Tx {
  /** 'type' | 'split' | 'merge' | 'cut' | 'paste' | 'indent' | 'move' | 'copy' | 'delete' | 'insert' | 'replace' | 'replaceAll' | 'comment' | 'format' | 'wrap' */
  kind: string;
  from: number;
  removed: string[];
  inserted: string[];
  /**
   * 撤销/重做后要恢复到的位置。历史原因存在三种形状：
   * Pos（大多数行操作）／Caret（粘贴、括号补全）／Selection（包裹选区）。
   * 消费方 applyTx 只按 Pos 读 `ch`；其余形状在运行时本就落不到位（旧行为），
   * 这里如实建模而不是悄悄改语义。
   */
  caretBefore: Pos | Caret | Selection | null;
  caretAfter: Pos | Caret | Selection | null;
  time: number;
}

/** 行操作（上移/复制/删除/插入/注释/格式化）的统一返回 */
export interface LineOpResult {
  lines: string[];
  from: number;
  to: number;
}

/** 按字符位置的装饰（括号匹配等），供 composeSpans 与 Prism token 合成 */
export interface Decoration {
  ch: number;
  len: number;
  cls: string;
}

/** composeSpans 的输出片段 */
export interface Span {
  text: string;
  cls: string | null;
  deco: string | null;
}

/** 查找命中（模型坐标） */
export interface Match {
  line: number;
  ch: number;
  len: number;
}

/** 查找面板的选项 */
export interface FindOptions {
  caseSensitive?: boolean;
  wholeWord?: boolean;
  regex?: boolean;
}

/** 无撤销栈的初始事务：新建的空事务用于类型占位 */
export type Maybe<T> = T | null;
