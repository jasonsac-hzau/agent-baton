package domain

import (
	"strings"
	"testing"
)

func TestScoreAgentsEmpty(t *testing.T) {
	if got := ScoreAgents(nil, "重构"); len(got) != 0 {
		t.Fatalf("空输入应返回空结果，得到 %d 项", len(got))
	}
}

func TestScoreAgentsReasonsAndGuard(t *testing.T) {
	scores := ScoreAgents([]AgentStats{{Agent: "a", Turns: 2, Steps: 4, Files: 2, Failures: 0, Replies: 1}}, "")
	if len(scores) != 1 {
		t.Fatalf("期望 1 项，得到 %d", len(scores))
	}
	reasons := strings.Join(scores[0].Reasons, " | ")
	if !strings.Contains(reasons, "2 轮 / 4 步") {
		t.Fatalf("缺少轮次摘要: %s", reasons)
	}
	if !strings.Contains(reasons, "每轮改 1.00 个文件") {
		t.Fatalf("每轮文件数应为两位小数: %s", reasons)
	}
	if !strings.Contains(reasons, "无失败记录") {
		t.Fatalf("无失败时应显式写明: %s", reasons)
	}
	if !strings.Contains(reasons, "样本偏少（<5 轮）") {
		t.Fatalf("2 轮必须提示样本偏少: %s", reasons)
	}
}

func TestScoreAgentsWeightsFollowTaskType(t *testing.T) {
	// A 改文件多，B 回复多；两类任务的偏好必须相反，否则权重表就是摆设
	stats := []AgentStats{
		{Agent: "a", Turns: 10, Steps: 10, Files: 10, Failures: 0, Replies: 1},
		{Agent: "b", Turns: 10, Steps: 10, Files: 0, Failures: 0, Replies: 9},
	}

	refactor := ScoreAgents(stats, "重构这个模块")
	if refactor[0].Agent != "a" {
		t.Fatalf("重构类任务应偏好改文件多的 a，得到 %v", refactor)
	}

	doc := ScoreAgents(stats, "写一份说明文档")
	if doc[0].Agent != "b" {
		t.Fatalf("文档类任务应偏好回复多的 b，得到 %v", doc)
	}
}

func TestScoreAgentsStableOrderOnTie(t *testing.T) {
	stats := []AgentStats{
		{Agent: "a", Turns: 10, Steps: 10, Files: 5, Failures: 1, Replies: 2},
		{Agent: "b", Turns: 10, Steps: 10, Files: 5, Failures: 1, Replies: 2},
	}
	scores := ScoreAgents(stats, "")
	if scores[0].Score != scores[1].Score {
		t.Fatalf("同数据应同分，得到 %d / %d", scores[0].Score, scores[1].Score)
	}
	if scores[0].Agent != "a" {
		t.Fatalf("同分应保持输入顺序，得到 %v", scores)
	}
}

func TestScoreAgentsZeroStepsDoesNotDivideByZero(t *testing.T) {
	scores := ScoreAgents([]AgentStats{{Agent: "a", Turns: 0, Steps: 0}}, "")
	if len(scores) != 1 {
		t.Fatalf("零数据也要给出结果，得到 %d 项", len(scores))
	}
	if scores[0].Score < 0 || scores[0].Score > 100 {
		t.Fatalf("分数越界: %d", scores[0].Score)
	}
}

func TestRound3(t *testing.T) {
	cases := map[float64]float64{0.3333333: 0.333, 1: 1, 0.5: 0.5, 0.6666: 0.667}
	for input, want := range cases {
		if got := Round3(input); got != want {
			t.Fatalf("Round3(%v) = %v，期望 %v", input, got, want)
		}
	}
}
