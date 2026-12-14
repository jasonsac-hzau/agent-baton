import type { ServerResponse } from 'node:http';
import { collectTurns } from '../data.js';
import { scoreAgents, type AgentStats } from '../../domain/route.js';

type SendJson = (res: ServerResponse, status: number, body: unknown) => void;

export interface RouteDeps {
  readonly projectRoot: string;
  readonly sendJson: SendJson;
}

const AGENTS = ['workbuddy', 'dsh', 'datalens'] as const;

/** 汇总某个工具的历史表现；不可用时不抛错，由调用方决定跳过或报错 */
async function collectStats(
  projectRoot: string,
  agent: string,
  limit: number,
): Promise<{ stats: AgentStats; tasks: string[] } | { reason: string }> {
  const collected = await collectTurns(projectRoot, { agent, limit });
  if (!collected.ok) return { reason: collected.error.message };

  let steps = 0;
  let files = 0;
  let failures = 0;
  let replies = 0;
  for (const turn of collected.data.turns) {
    steps += turn.steps.length;
    files += turn.fileCount;
    failures += turn.failures;
    replies += turn.steps.filter((step) => step.kind === 'reply').length;
  }

  return {
    stats: { agent, turns: collected.data.turns.length, steps, files, failures, replies },
    tasks: collected.data.turns.map((turn) => turn.userInput.summary).filter((text) => text.length > 0),
  };
}

async function handleRoute(url: URL, res: ServerResponse, deps: RouteDeps): Promise<void> {
  const task = url.searchParams.get('task') ?? '';
  const stats: AgentStats[] = [];
  const skipped: Array<{ agent: string; reason: string }> = [];

  for (const agent of AGENTS) {
    const loaded = await collectStats(deps.projectRoot, agent, 400);
    if ('reason' in loaded) {
      skipped.push({ agent, reason: loaded.reason });
      continue;
    }
    stats.push(loaded.stats);
  }

  const scores = scoreAgents(stats, task);
  deps.sendJson(res, 200, {
    ok: true,
    task,
    recommendation: scores[0]?.agent ?? null,
    scores,
    skipped,
    note: '基于本地历史会话的启发式打分，样本不足时仅供参考',
  });
}

async function handleBacktest(res: ServerResponse, deps: RouteDeps): Promise<void> {
  const stats: AgentStats[] = [];
  const tasksByAgent = new Map<string, string[]>();

  for (const agent of AGENTS) {
    const loaded = await collectStats(deps.projectRoot, agent, 200);
    if ('reason' in loaded) continue;
    stats.push(loaded.stats);
    tasksByAgent.set(agent, loaded.tasks);
  }

  // 只有一个候选时「命中率」恒为 1，不含任何区分度信息，必须显式拒绝给指标
  if (stats.length < 2) {
    deps.sendJson(res, 200, {
      ok: true,
      evaluable: false,
      reason: `只有 ${stats.length} 个工具具备历史数据，无法评估区分度`,
      agents: stats.map((item) => item.agent),
    });
    return;
  }

  const perAgent: Array<{ agent: string; total: number; matched: number; rate: number }> = [];
  let total = 0;
  let matched = 0;

  for (const [agent, tasks] of tasksByAgent) {
    let hit = 0;
    for (const task of tasks) {
      if (scoreAgents(stats, task)[0]?.agent === agent) hit += 1;
    }
    total += tasks.length;
    matched += hit;
    perAgent.push({
      agent,
      total: tasks.length,
      matched: hit,
      rate: tasks.length > 0 ? Number((hit / tasks.length).toFixed(3)) : 0,
    });
  }

  deps.sendJson(res, 200, {
    ok: true,
    evaluable: true,
    overall: total > 0 ? Number((matched / total).toFixed(3)) : 0,
    sample: total,
    perAgent,
    note: '用各工具自己的历史任务文本回测同一打分器，属样本内评估，偏乐观；仅用于判断打分器是否完全失去区分度',
  });
}

/** 命中返回 true，由调用方决定是否继续匹配后续路由 */
export async function handleRouteRequest(url: URL, res: ServerResponse, deps: RouteDeps): Promise<boolean> {
  if (url.pathname === '/api/v1/route') {
    await handleRoute(url, res, deps);
    return true;
  }
  if (url.pathname === '/api/v1/route/backtest') {
    await handleBacktest(res, deps);
    return true;
  }
  return false;
}
