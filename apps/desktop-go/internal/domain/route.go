package domain

import (
	"math"
	"regexp"
	"sort"
	"strconv"
)

// 工具选择打分：刻意保持为**可解释的启发式**，不做黑箱——每条建议都附带支撑它的
// 数字，用户能自己判断该不该信。数据不足时明确降级为「无偏好」。

// AgentStats 是某个工具的历史表现。
type AgentStats struct {
	Agent    string `json:"agent"`
	Turns    int    `json:"turns"`
	Steps    int    `json:"steps"`
	Files    int    `json:"files"`
	Failures int    `json:"failures"`
	Replies  int    `json:"replies"`
}

// AgentScore 是打分结果。
type AgentScore struct {
	Agent   string   `json:"agent"`
	Score   int      `json:"score"`
	Reasons []string `json:"reasons"`
}

const minTurnsForConfidence = 5

type profile struct {
	filesPerTurn float64
	failureRate  float64
	replyRate    float64
	stepsPerTurn float64
}

type weights struct {
	files   float64
	failure float64
	reply   float64
	steps   float64
}

func profileOf(stats AgentStats) profile {
	steps := math.Max(float64(stats.Steps), 1)
	turns := math.Max(float64(stats.Turns), 1)
	return profile{
		filesPerTurn: float64(stats.Files) / turns,
		failureRate:  float64(stats.Failures) / steps,
		replyRate:    float64(stats.Replies) / steps,
		stepsPerTurn: steps / turns,
	}
}

var (
	refactorTask = regexp.MustCompile(`(?i)重构|迁移|批量|重写|多文件|架构|拆分`)
	docTask      = regexp.MustCompile(`(?i)文档|说明|总结|方案|报告|ppt|介绍`)
	debugTask    = regexp.MustCompile(`(?i)调试|修复|测试|排查|命令|脚本|构建`)
)

// weightsFor 给出任务类型对应的权重；权重之和不必为 1，最终做归一化。
func weightsFor(task string) weights {
	switch {
	case refactorTask.MatchString(task):
		return weights{files: 1.0, failure: 1.2, reply: 0.1, steps: 0.3}
	case docTask.MatchString(task):
		return weights{files: 0.2, failure: 0.4, reply: 1.2, steps: 0.2}
	case debugTask.MatchString(task):
		return weights{files: 0.5, failure: 1.0, reply: 0.3, steps: 0.6}
	default:
		return weights{files: 0.6, failure: 0.8, reply: 0.5, steps: 0.4}
	}
}

// fixed 复刻 JS 的 toFixed：固定小数位，四舍五入。
func fixed(value float64, digits int) string {
	return strconv.FormatFloat(value, 'f', digits, 64)
}

// ScoreAgents 计算 0–100 的相对分数。失败率与每轮步数是负向指标，其余正向。
func ScoreAgents(statsList []AgentStats, task string) []AgentScore {
	if len(statsList) == 0 {
		return []AgentScore{}
	}
	w := weightsFor(task)

	profiles := make([]profile, len(statsList))
	maxFiles, maxFailure, maxReply, maxSteps := 0.001, 0.001, 0.001, 0.001
	for index, stats := range statsList {
		profiles[index] = profileOf(stats)
		maxFiles = math.Max(maxFiles, profiles[index].filesPerTurn)
		maxFailure = math.Max(maxFailure, profiles[index].failureRate)
		maxReply = math.Max(maxReply, profiles[index].replyRate)
		maxSteps = math.Max(maxSteps, profiles[index].stepsPerTurn)
	}

	totalWeight := w.files + w.failure + w.reply + w.steps

	scores := make([]AgentScore, 0, len(statsList))
	for index, stats := range statsList {
		p := profiles[index]
		positive := (w.files*(p.filesPerTurn/maxFiles) + w.reply*(p.replyRate/maxReply)) / totalWeight
		negative := (w.failure*(p.failureRate/maxFailure) + w.steps*(p.stepsPerTurn/maxSteps)) / totalWeight
		raw := math.Max(0, math.Min(1, positive+(1-negative)*0.5))
		score := int(math.Round(raw * 100))

		reasons := make([]string, 0, 4)
		reasons = append(reasons, strconv.Itoa(stats.Turns)+" 轮 / "+strconv.Itoa(stats.Steps)+
			" 步，每轮改 "+fixed(p.filesPerTurn, 2)+" 个文件")
		if p.failureRate > 0 {
			reasons = append(reasons, "失败率 "+fixed(p.failureRate*100, 1)+"%")
		} else {
			reasons = append(reasons, "无失败记录")
		}
		if p.replyRate > 0.02 {
			reasons = append(reasons, "回复占比 "+fixed(p.replyRate*100, 0)+"%")
		}
		if stats.Turns < minTurnsForConfidence {
			reasons = append(reasons, "样本偏少（<"+strconv.Itoa(minTurnsForConfidence)+" 轮），仅供参考")
		}
		scores = append(scores, AgentScore{Agent: stats.Agent, Score: score, Reasons: reasons})
	}

	// 稳定排序：分数相同时保持输入顺序（与 JS Array.sort 的稳定性一致）
	sort.SliceStable(scores, func(i, j int) bool { return scores[i].Score > scores[j].Score })
	return scores
}

// Round3 复刻 `Number(x.toFixed(3))`：保留三位小数并转回数字。
func Round3(value float64) float64 {
	return math.Round(value*1000) / 1000
}
