const ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';
const TIME_LEN = 10;
const RANDOM_LEN = 16;

let lastTime = -1;
let lastRandom: number[] = [];

function encodeTime(time: number): string {
  let remaining = time;
  let out = '';
  for (let i = 0; i < TIME_LEN; i += 1) {
    out = ALPHABET.charAt(remaining % 32) + out;
    remaining = Math.floor(remaining / 32);
  }
  return out;
}

function randomValues(): number[] {
  const bytes = new Uint8Array(RANDOM_LEN);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b % 32);
}

function incrementRandom(values: number[]): boolean {
  for (let i = values.length - 1; i >= 0; i -= 1) {
    const current = values[i] ?? 0;
    if (current < 31) {
      values[i] = current + 1;
      return true;
    }
    values[i] = 0;
  }
  return false;
}

/**
 * Crockford Base32 ULID：26 字符，前 10 位时间序，后 16 位随机。
 * 同毫秒内单调递增，保证字典序等于创建序。
 */
export function createUlid(now: number = Date.now()): string {
  if (now === lastTime) {
    if (!incrementRandom(lastRandom)) {
      lastTime += 1;
      lastRandom = randomValues();
    }
  } else {
    lastTime = now;
    lastRandom = randomValues();
  }
  const body = lastRandom.map((n) => ALPHABET.charAt(n)).join('');
  return encodeTime(lastTime) + body;
}

export function isUlid(value: string): boolean {
  if (value.length !== TIME_LEN + RANDOM_LEN) return false;
  return Array.from(value).every((ch) => ALPHABET.includes(ch));
}

/** 仅测试使用：重置单调计数器，避免用例间互相影响 */
export function resetUlidState(): void {
  lastTime = -1;
  lastRandom = [];
}
