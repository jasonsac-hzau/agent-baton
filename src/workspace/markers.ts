import { existsSync } from 'node:fs';
import { join } from 'node:path';

/**
 * L0：目录内标记文件。
 *
 * 只回答「哪个工具碰过这个目录」，不回答「哪些会话属于它」。
 * 实测反例：`Desktop/sheep_d` 有会话但零标记，所以它只能当快路径与展示信号，
 * 不能当会话归属的判据（那一层靠 `probe.ts` 读会话里的 cwd）。
 */
export interface WorkspaceMarkers {
  /** 该目录已被 Baton 纳管（存在 .baton/board.db） */
  readonly managed: boolean;
  /** 存在痕迹的工具 */
  readonly tools: readonly string[];
  /** 存在约定文件（AGENTS.md / CLAUDE.md），其他 agent 会读 */
  readonly conventions: readonly string[];
  readonly isGitRepo: boolean;
}

interface MarkerSpec {
  readonly label: string;
  readonly path: string;
}

const TOOL_MARKERS: readonly MarkerSpec[] = [
  { label: 'baton', path: '.baton' },
  { label: 'workbuddy', path: '.workbuddy' },
  { label: 'claude', path: '.claude' },
  { label: 'dsh', path: '.dsh' },
  { label: 'datalens', path: '.datalens' },
];

const CONVENTION_MARKERS: readonly MarkerSpec[] = [
  { label: 'AGENTS.md', path: 'AGENTS.md' },
  { label: 'CLAUDE.md', path: 'CLAUDE.md' },
];

export function scanMarkers(dir: string): WorkspaceMarkers {
  const tools: string[] = [];
  for (const spec of TOOL_MARKERS) {
    if (existsSync(join(dir, spec.path))) tools.push(spec.label);
  }

  const conventions: string[] = [];
  for (const spec of CONVENTION_MARKERS) {
    if (existsSync(join(dir, spec.path))) conventions.push(spec.label);
  }

  return {
    managed: tools.includes('baton'),
    tools,
    conventions,
    isGitRepo: existsSync(join(dir, '.git')),
  };
}
