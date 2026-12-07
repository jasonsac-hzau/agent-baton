/**
 * 工具选择打分。
 *
 * 刻意保持为**可解释的启发式**，不做黑箱：每条建议都附带支撑它的数字，
 * 用户能自己判断该不该信。数据不足时明确降级为「无偏好」。
 */
export interface AgentStats {
  readonly agent: string;
  readonly turns: number;
  readonly steps: number;
  readonly files: number;
  readonly failures: number;
  readonly replies: number;
}

export interface AgentScore {
  readonly agent: string;
  readonly score: number;
  readonly reasons: readonly string[];
}

interface Profile {
  readonly filesPerTurn: number;
  readonly failureRate: number;
  readonly replyRate: number;
  readonly stepsPerTurn: number;
}

const MIN_TURNS_FOR_CONFIDENCE = 5;

function profileOf(stats: AgentStats): Profile {
  const steps = Math.max(stats.steps, 1);
  return {
    filesPerTurn: stats.files / Math.max(stats.turns, 1),
    failureRate: stats.failures / steps,
    replyRate: stats.replies / steps,
    stepsPerTurn: steps / Math.max(stats.turns, 1),
  };
}

/** 任务类型 → 各项指标权重。权重之和不必为 1，最终做归一化 */
function weightsFor(task: string): { files: number; failure: number; reply: number; steps: number } {
  if (/重构|迁移|批量|重写|多文件|架构|拆分/iu.test(task)) {
    return { files: 1.0, failure: 1.2, reply: 0.1, steps: 0.3 };
  }
  if (/文档|说明|总结|方案|报告|ppt|介绍/iu.test(task)) {
    return { files: 0.2, failure: 0.4, reply: 1.2, steps: 0.2 };
  }
  if (/调试|修复|测试|排查|命令|脚本|构建/iu.test(task)) {
    return { files: 0.5, failure: 1.0, reply: 0.3, steps: 0.6 };
  }
  return { files: 0.6, failure: 0.8, reply: 0.5, steps: 0.4 };
}

/**
 * 分数 = 加权后的相对表现，范围 0–100。
 * 失败率与每轮步数是负向指标，其余正向。
 */
export function scoreAgents(statsList: readonly AgentStats[], task: string): readonly AgentScore[] {
  if (statsList.length === 0) return [];
  const weights = weightsFor(task);
  const profiles = statsList.map((stats) => ({ stats, profile: profileOf(stats) }));

  const max = {
    files: Math.max(...profiles.map((p) => p.profile.filesPerTurn), 0.001),
    failure: Math.max(...profiles.map((p) => p.profile.failureRate), 0.001),
    reply: Math.max(...profiles.map((p) => p.profile.replyRate), 0.001),
    steps: Math.max(...profiles.map((p) => p.profile.stepsPerTurn), 0.001),
  };

  const totalWeight = weights.files + weights.failure + weights.reply + weights.steps;

  return profiles
    .map(({ stats, profile }) => {
      const positive =
        (weights.files * (profile.filesPerTurn / max.files) +
          weights.reply * (profile.replyRate / max.reply)) /
        totalWeight;
      const negative =
        (weights.failure * (profile.failureRate / max.failure) +
          weights.steps * (profile.stepsPerTurn / max.steps)) /
        totalWeight;
      const raw = Math.max(0, Math.min(1, positive + (1 - negative) * 0.5));
      const score = Math.round(raw * 100);

      const reasons: string[] = [
        `${stats.turns} 轮 / ${stats.steps} 步，每轮改 ${profile.filesPerTurn.toFixed(2)} 个文件`,
      ];
      if (profile.failureRate > 0) {
        reasons.push(`失败率 ${(profile.failureRate * 100).toFixed(1)}%`);
      } else {
        reasons.push('无失败记录');
      }
      if (profile.replyRate > 0.02) {
        reasons.push(`回复占比 ${(profile.replyRate * 100).toFixed(0)}%`);
      }
      if (stats.turns < MIN_TURNS_FOR_CONFIDENCE) {
        reasons.push(`样本偏少（<${MIN_TURNS_FOR_CONFIDENCE} 轮），仅供参考`);
      }
      return { agent: stats.agent, score, reasons };
    })
    .sort((a, b) => b.score - a.score);
}
