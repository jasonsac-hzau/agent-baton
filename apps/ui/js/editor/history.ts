/**
 * 撤销栈：行区间增量事务。
 *
 * 为什么不用浏览器原生 undo：`render()` 用 `replaceChildren` 重建 DOM，每次
 * 重建都清空原生撤销栈，`Ctrl+Z` 会撤到不可预测的位置（EDITOR-CORE §5）。
 *
 * 事务只记「受影响的行区间」，不存全文快照——7000 行 × 200 步按全文存是
 * 142KB × 200 ≈ 28MB，不可接受。
 *
 * 事务形态：
 *   { from, removed: string[], inserted: string[], caretBefore, caretAfter, kind, time }
 *   - from：起始文档行
 *   - removed：被替换掉的行（撤销时写回）
 *   - inserted：新内容（重做时写回）
 * 应用方式统一为 `lines.splice(from, inserted.length, ...removed)`。
 */

import type { Tx } from './types.js';

export function createHistory({ limit = 200, mergeWindow = 400 }: { limit?: number; mergeWindow?: number } = {}) {
  const undoStack: Tx[] = [];
  const redoStack: Tx[] = [];

  /** 连续单行输入合并：同一行、间隔小于窗口、都是单行替换 */
  function mergeable(prev: Tx | undefined, tx: Tx): boolean {
    return (
      prev !== undefined &&
      prev.kind === 'type' &&
      tx.kind === 'type' &&
      tx.time - prev.time < mergeWindow &&
      tx.from === prev.from &&
      prev.removed.length === 1 &&
      prev.inserted.length === 1 &&
      tx.removed.length === 1 &&
      tx.inserted.length === 1
    );
  }

  return {
    push(tx: Tx): void {
      const prev = undoStack[undoStack.length - 1];
      if (mergeable(prev, tx)) {
        // 保留最初的 removed，只更新到最新 inserted——一次撤销退回整段输入
        prev.inserted[0] = tx.inserted[0];
        prev.caretAfter = tx.caretAfter;
        prev.time = tx.time;
      } else {
        undoStack.push(tx);
        if (undoStack.length > limit) undoStack.shift();
      }
      // 任何新编辑都让重做链失效（与 VSCode 一致）
      redoStack.length = 0;
    },

    undo(): Tx | null {
      const tx = undoStack.pop();
      if (tx === undefined) return null;
      redoStack.push(tx);
      return tx;
    },

    redo(): Tx | null {
      const tx = redoStack.pop();
      if (tx === undefined) return null;
      undoStack.push(tx);
      return tx;
    },

    canUndo: () => undoStack.length > 0,
    canRedo: () => redoStack.length > 0,
    depth: () => undoStack.length,
    clear(): void {
      undoStack.length = 0;
      redoStack.length = 0;
    },
  };
}
