/**
 * 文档行 ↔ 视觉行映射。
 *
 * 现在折叠未启用，映射是恒等的；但**这一层必须提前存在**：渲染窗口、滚动、
 * 光标定位、行号显示现在全都直接用文档行号，一旦加折叠就要全部换成视觉行，
 * 那是后面每一处都要返工。先把入口收敛在这里，P6 只需替换本文件的实现。
 *
 * 折叠启用后的语义（EDITOR-CORE §4）：
 *   visualCount = 文档行数 − Σ(每个折叠区间隐藏的行数)
 *   toVisual(doc) = doc 之前的视觉行数（折叠区间内的行指向折叠起始行的视觉位置）
 *   toDoc(visual) = 该视觉行对应的文档行（落在折叠区间时返回区间起始行）
 */

export function createLineMap(total) {
  let count = Math.max(0, total);

  return {
    /** 视觉行总数，用于 sizer 高度与滚动范围 */
    get visualCount() {
      return count;
    },
    /** 文档行总数 */
    get total() {
      return count;
    },
    /** 行数变化（spliceLines 后调用），恒等映射下与文档行数一致 */
    resize(nextTotal) {
      count = Math.max(0, nextTotal);
    },
    /** 文档行 → 视觉行。恒等：直接返回入参，调用方无需感知差异 */
    toVisual(docLine) {
      return docLine;
    },
    /** 视觉行 → 文档行 */
    toDoc(visualLine) {
      return visualLine;
    },
    /** 是否恒等（折叠未启用）。调试与断言用 */
    isIdentity() {
      return true;
    },
    /** P6 接口占位：设置折叠区间后重建前缀表 */
    setFolds(foldStarts) {
      void foldStarts;
    },
  };
}
