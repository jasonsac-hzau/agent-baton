/**
 * 文档行 ↔ 视觉行映射。
 *
 * P1 时映射是恒等的（折叠未启用），但这一层先立起来：渲染窗口、滚动、光标定位、
 * 行号显示当时就全走它，所以 P6 只需替换本文件的实现，调用方一行不用改。
 *
 * 语义（EDITOR-CORE §4）：
 *   visualCount = 文档行数 − Σ(每个折叠区间隐藏的行数)
 *   toVisual(doc) = 该行之前还剩几个可见行；**折叠区间内的行一律指向折叠起始行**，
 *                   这样「跳到被折叠的某行」不会算出越界的视觉行号
 *   toDoc(visual) = 该视觉行对应的文档行
 */

/** 排序 + 裁剪 + 合并重叠。区间语义：start 行可见，start+1..end 隐藏 */
function normalizeFolds(list, count) {
  const limit = Math.max(0, count);
  const valid = [];
  for (const raw of list ?? []) {
    if (raw === null || raw === undefined) continue;
    const start = Math.max(0, Math.min(Number(raw.start) || 0, limit - 1));
    const end = Math.min(limit - 1, Number(raw.end) || 0);
    if (end > start) valid.push({ start, end });
  }
  valid.sort((a, b) => a.start - b.start || a.end - b.end);
  const merged = [];
  for (const f of valid) {
    const last = merged[merged.length - 1];
    // 起点落在已有区间内（含起点相同）就合并——否则两个折叠会互相吞行
    if (last !== undefined && f.start <= last.end) {
      if (f.end > last.end) last.end = f.end;
    } else {
      merged.push({ start: f.start, end: f.end });
    }
  }
  return merged;
}

export function createLineMap(total, initialFolds = []) {
  let count = Math.max(0, total);
  let folds = normalizeFolds(initialFolds, count);
  let visualCount = count;
  let vToD = [];
  let dToV = [];

  function rebuild() {
    const mapV = [];
    const mapD = new Array(count);
    let visual = 0;
    let i = 0;
    let fi = 0;
    while (i < count) {
      mapV.push(i);
      mapD[i] = visual;
      visual += 1;
      const fold = folds[fi];
      if (fold !== undefined && fold.start === i) {
        for (let hidden = i + 1; hidden <= fold.end; hidden += 1) mapD[hidden] = visual - 1;
        i = fold.end + 1;
        fi += 1;
      } else {
        i += 1;
      }
    }
    vToD = mapV;
    dToV = mapD;
    visualCount = visual;
  }

  rebuild();

  function clamp(value) {
    return Math.max(0, Math.min(value, count - 1));
  }

  function toVisual(docLine) {
    if (count === 0) return 0;
    return dToV[clamp(docLine)] ?? 0;
  }

  return {
    /** 视觉行总数，用于 sizer 高度与滚动范围 */
    get visualCount() {
      return visualCount;
    },
    /** 文档行总数 */
    get total() {
      return count;
    },
    /** 行数变化（spliceLines 后调用）：折叠区间裁剪到新范围再重建 */
    resize(nextTotal) {
      count = Math.max(0, nextTotal);
      folds = normalizeFolds(folds, count);
      rebuild();
    },
    /** 文档行 → 视觉行（折叠内的行返回所属折叠起始行的视觉位置） */
    toVisual,
    /** 视觉行 → 文档行 */
    toDoc(visualLine) {
      if (count === 0) return 0;
      const v = Math.max(0, Math.min(visualLine, vToD.length - 1));
      return vToD[v] ?? 0;
    },
    /** 是否恒等（无折叠）。调试与断言用 */
    isIdentity() {
      return visualCount === count;
    },
    /** 设置折叠区间（会排序、裁剪、合并重叠） */
    setFolds(list) {
      folds = normalizeFolds(list, count);
      rebuild();
    },
    /** 当前折叠区间（渲染折叠标记、判断某行是否为折叠头时用） */
    getFolds() {
      return folds.map((f) => ({ ...f }));
    },
    /** 该文档行之前有几个可见行（不含自身） */
    hiddenBefore(docLine) {
      return clamp(docLine) - toVisual(docLine);
    },
  };
}
