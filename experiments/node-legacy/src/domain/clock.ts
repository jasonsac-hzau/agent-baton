export interface Clock {
  now(): Date;
  nowIso(): string;
}

export const systemClock: Clock = {
  now: () => new Date(),
  nowIso: () => new Date().toISOString(),
};

/** 测试用：时间固定，可手动推进 */
export function fixedClock(iso: string): Clock {
  let current = new Date(iso).getTime();
  return {
    now: () => new Date(current),
    nowIso: () => new Date(current).toISOString(),
  };
}

export function advance(clock: Clock, ms: number): void {
  const base = clock.now().getTime();
  clock.now = () => new Date(base + ms);
  clock.nowIso = () => new Date(base + ms).toISOString();
}
