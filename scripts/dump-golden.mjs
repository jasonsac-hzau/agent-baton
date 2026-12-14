#!/usr/bin/env node
/**
 * 基准快照（golden）导出：用**合成 fixture** 起一个真实的 Node 服务，抓取读视图接口的响应，
 * 把易变字段替换成占位符后写到 testdata/golden/。
 *
 * 为什么不用真实会话：真实会话每天都在变，导出的快照第二天就对不上，起不到「基线」作用；
 * 而且 CONVENTIONS.md §6 明确禁止把真实会话内容提交进仓库。
 *
 * 为什么用固定 fixture 路径：路径本身会出现在响应里（root / workspace / sessionPath），
 * 放 .cadt/tmp 下既不入库又能在多次运行间保持一致；仍然会把前缀归一成 __FIXTURE__，
 * 避免仓库换个位置就全量 diff。
 *
 * 用法：npm run golden（需先 npm run build，golden 比对的是编译产物）
 */
import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdir, readFile, rm, writeFile } from 'node:fs/promises';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { zstdCompressSync } from 'node:zlib';
import { encodeProjectPath as encodeWorkbuddy } from '../experiments/node-legacy/dist/src/adapters/workbuddy/locator.js';
import { encodeProjectPath as encodeDsh } from '../experiments/node-legacy/dist/src/adapters/dsh/locator.js';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '..');
const FIXTURE_ROOT = join(ROOT, '.cadt', 'tmp', 'golden-fixture');
const WS = join(FIXTURE_ROOT, 'ws');
const HOME_DIR = join(FIXTURE_ROOT, 'home');
const APPDATA_DIR = join(FIXTURE_ROOT, 'appdata');
const OUT_DIR = join(ROOT, 'testdata', 'golden');
const TOKEN = 'golden-fixture-token';

/**
 * 读视图接口；顺序即 manifest 顺序。
 *
 * 每个请求都显式带 `workspace=`：不带时服务端会走「注册表 active → 进程 cwd 回溯」，
 * 而 fixture 目录位于仓库内，回溯会命中仓库根的 `.baton`，拿到的是仓库而不是 fixture。
 * 显式传参同时也让快照与仓库放在哪无关。
 */
const WS_QUERY = `workspace=${encodeURIComponent(WS.replaceAll('\\', '/')).replaceAll('%2F', '/')}`;
const withWs = (path) => `${path}${path.includes('?') ? '&' : '?'}${WS_QUERY}`;

const ENDPOINTS = [
  ['health', withWs('/api/v1/health')],
  ['workspaces', withWs('/api/v1/workspaces')],
  ['messages-all', withWs('/api/v1/messages?agent=all&limit=50')],
  ['messages-incremental', withWs('/api/v1/messages?agent=all&since=2030-01-01T00:00:00.000Z')],
  ['timeline', withWs('/api/v1/timeline?limit=50')],
  ['turns-workbuddy', withWs('/api/v1/turns?agent=workbuddy&limit=10')],
  ['fs-list', withWs('/api/v1/fs/list?path=.')],
  ['fs-read', withWs('/api/v1/fs/read?path=README.md')],
  ['fs-stat', withWs('/api/v1/fs/stat?path=src/a.ts')],
  ['route', withWs('/api/v1/route?task=%E5%AF%BC%E5%87%BA%E4%B8%80%E4%B8%AA%E6%8A%A5%E8%A1%A8')],
];

const WS_POSIX = WS.replaceAll('\\', '/');
/** fixture 根（ws 的上一级）：sessionPath 落在 home/ 下，不在 ws 里，必须一起归一 */
const ROOT_POSIX = FIXTURE_ROOT.replaceAll('\\', '/');
/** 三工具的目录编码里内嵌了绝对路径，快照里统一成 __ENC__ 才能跨机器比较 */
const ENCODED = encodeWorkbuddy(WS);

function toPosix(value) {
  return value.replaceAll('\\', '/');
}

const ISO_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/;
/** 数值型易变字段（mtime 甚至是浮点） */
const VOLATILE_NUMBERS = new Set(['mtime', 'lastActiveMs']);

/**
 * 归一化：路径前缀、时间戳、游标。
 * 只按「键名 + 形态」判断，不靠具体值——否则 fixture 一改就要跟着改这里。
 */
function normalize(value, key = '') {
  if (Array.isArray(value)) return value.map((item) => normalize(item));
  if (value !== null && typeof value === 'object') {
    const out = {};
    for (const [k, v] of Object.entries(value)) out[k] = normalize(v, k);
    return out;
  }
  if (typeof value === 'string') {
    if (key === 'cursor') return '__CURSOR__';
    if (value.startsWith('__FIXTURE__')) return value;
    // 编码后的项目目录名内嵌了绝对路径，只能整段替换，不能按前缀归一
    if (value.includes(ENCODED)) value = value.replaceAll(ENCODED, '__ENC__');
    const posix = toPosix(value);
    // 长前缀优先：ws 在 fixture 根之下，先比 ws 才能得到 `__FIXTURE__/src/a.ts` 这种相对形态
    if (posix === WS_POSIX) return '__FIXTURE__';
    if (posix.startsWith(`${WS_POSIX}/`)) return `__FIXTURE__${posix.slice(WS_POSIX.length)}`;
    if (posix === ROOT_POSIX) return '__FIXTURE_ROOT__';
    if (posix.startsWith(`${ROOT_POSIX}/`)) return `__FIXTURE_ROOT__${posix.slice(ROOT_POSIX.length)}`;
    if (ISO_RE.test(value)) return '__TS__';
    return value;
  }
  if (typeof value === 'number' && VOLATILE_NUMBERS.has(key)) return '__NUM__';
  return value;
}

/**
 * 列表顺序不属于契约（明显性由使用方按需排序），这里统一按稳定键排序，
 * 否则一次运行里 workbuddy/dsh/datalens 的 mtime 先后差异会让快照假失败。
 */
function stabilize(payload) {
  const byPath = (a, b) => String(a.path ?? '').localeCompare(String(b.path ?? ''));
  const byTool = (a, b) => String(a.tool ?? '').localeCompare(String(b.tool ?? ''));
  if (Array.isArray(payload.items)) payload.items.sort(byPath);
  if (Array.isArray(payload.candidates)) payload.candidates.sort(byPath);
  for (const item of [...(payload.items ?? []), ...(payload.candidates ?? [])]) {
    if (Array.isArray(item.traces)) item.traces.sort(byTool);
  }
  return payload;
}

async function readFixture(rel) {
  return readFile(join(ROOT, 'testdata', 'sessions', rel), 'utf8');
}

/**
 * 把 fixture 复制成三个工具各自的目录布局。
 * 目录名用真实编码函数算，而不是手抄一份规则——编码规则改了这里会立刻跟着变。
 */
async function seedFixture() {
  await rm(FIXTURE_ROOT, { recursive: true, force: true });
  await mkdir(join(WS, 'src'), { recursive: true });

  await writeFile(
    join(WS, 'README.md'),
    '# Fixture 工作区\n\n这是 golden 快照用的最小工作区，不含任何真实项目内容。\n',
    'utf8',
  );
  await writeFile(join(WS, 'src', 'a.ts'), 'export const a = 1;\n', { encoding: 'utf8' });

  // WorkBuddy：~/.workbuddy/projects/<enc>/<session>.jsonl
  const wbDir = join(HOME_DIR, '.workbuddy', 'projects', encodeWorkbuddy(WS));
  await mkdir(wbDir, { recursive: true });
  await writeFile(
    join(wbDir, 'session-fixture-01.jsonl'),
    (await readFixture('workbuddy/session-fixture-01.jsonl')).replaceAll('{{WS}}', toPosix(WS)),
    'utf8',
  );

  // dsh：~/.dsh/sessions/<enc>/<session>/session.v4.jsonl.zstd，写成**两帧**拼接，
  // 与真实文件一致（每次追加新增一帧），专门用来覆盖多帧解压路径
  const dshDir = join(HOME_DIR, '.dsh', 'sessions', encodeDsh(WS), 'session-fixture-01');
  await mkdir(dshDir, { recursive: true });
  const dshLines = (await readFixture('dsh/session-fixture-01.jsonl'))
    .replaceAll('{{WS}}', toPosix(WS))
    .trimEnd()
    .split('\n');
  const half = Math.ceil(dshLines.length / 2);
  const frame1 = zstdCompressSync(Buffer.from(`${dshLines.slice(0, half).join('\n')}\n`, 'utf8'));
  const frame2 = zstdCompressSync(Buffer.from(`${dshLines.slice(half).join('\n')}\n`, 'utf8'));
  await writeFile(join(dshDir, 'session.v4.jsonl.zstd'), Buffer.concat([frame1, frame2]));

  // CaDt-DataLens：%APPDATA%/CandySweet/CaDt-DataLens/ai-sessions/<bucket>/session-*/…
  const bucket = join(APPDATA_DIR, 'CandySweet', 'CaDt-DataLens', 'ai-sessions', 'bucket01');
  await mkdir(join(bucket, 'session-fixture-01'), { recursive: true });
  await writeFile(join(bucket, 'ws.json'), JSON.stringify({ workspace: toPosix(WS) }), 'utf8');
  await writeFile(
    join(bucket, 'session-fixture-01', 'session.v1.jsonl'),
    (await readFixture('datalens/session.v1.jsonl')).replaceAll('{{WS}}', toPosix(WS)),
    'utf8',
  );
  await writeFile(
    join(bucket, 'session-fixture-01', 'meta.json'),
    await readFixture('datalens/meta.json'),
    'utf8',
  );
}

function startServer() {
  const child = spawn(process.execPath, [join(ROOT, 'experiments', 'node-legacy', 'bin', 'baton.mjs'), 'serve', '--port', '0'], {
    cwd: WS,
    env: {
      ...process.env,
      HOME: HOME_DIR,
      USERPROFILE: HOME_DIR,
      APPDATA: APPDATA_DIR,
      BATON_TOKEN: TOKEN,
      BATON_ENABLE_ACP: '0',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });

  const port = new Promise((resolvePromise, reject) => {
    let buffer = '';
    const timer = setTimeout(() => reject(new Error('等待 BATON_READY 超时')), 20_000);
    child.stdout.setEncoding('utf8');
    child.stdout.on('data', (chunk) => {
      buffer += chunk;
      const hit = /BATON_READY port=(\d+)/.exec(buffer);
      if (hit === null) return;
      clearTimeout(timer);
      resolvePromise(Number(hit[1]));
    });
    child.once('exit', (code) => {
      clearTimeout(timer);
      reject(new Error(`服务提前退出（code=${String(code)}）`));
    });
    child.stderr.setEncoding('utf8');
    child.stderr.on('data', (chunk) => process.stderr.write(chunk));
  });

  return { child, port };
}

async function fetchJson(port, path) {
  const res = await fetch(`http://127.0.0.1:${String(port)}${path}`, {
    headers: { Authorization: `Bearer ${TOKEN}` },
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`${path} → ${String(res.status)} ${text.slice(0, 200)}`);
  return JSON.parse(text);
}

async function main() {
  await readFile(join(ROOT, 'experiments', 'node-legacy', 'dist', 'src', 'cli', 'index.js'));
  await seedFixture();
  await mkdir(OUT_DIR, { recursive: true });

  const { child, port } = startServer();
  const entries = {};
  try {
    const actualPort = await port;
    for (const [name, path] of ENDPOINTS) {
      const payload = normalize(stabilize(await fetchJson(actualPort, path)));
      const body = `${JSON.stringify(payload, null, 2)}\n`;
      await writeFile(join(OUT_DIR, `${name}.json`), body, 'utf8');
      entries[name] = {
        path,
        file: `${name}.json`,
        bytes: Buffer.byteLength(body, 'utf8'),
        sha256: createHash('sha256').update(body, 'utf8').digest('hex'),
      };
      console.log(`✓ ${name.padEnd(20)} ${String(Buffer.byteLength(body, 'utf8')).padStart(7)} B  ${path}`);
    }
  } finally {
    child.kill();
  }

  const manifest = {
    note: '由 scripts/dump-golden.mjs 生成。时间戳/游标/mtime 已归一为 __TS__ / __CURSOR__ / __NUM__，路径前缀为 __FIXTURE__。列表顺序不属于契约。',
    fixture: 'testdata/sessions/**（合成最小会话，不含真实数据）',
    endpoints: entries,
  };
  await writeFile(join(OUT_DIR, 'manifest.json'), `${JSON.stringify(manifest, null, 2)}\n`, 'utf8');
  console.log(`\n已写入 ${String(Object.keys(entries).length)} 份快照 → testdata/golden/`);
}

main().catch((error) => {
  console.error(`golden 导出失败：${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
});
