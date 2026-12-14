package server

import (
	"net/http"
	"net/url"
	"strconv"

	"baton/internal/domain"
	"baton/internal/shared/codes"
)

// /route 与 /route/backtest：按历史表现推荐工具，并给出可回测的区分度检查。
//
// 打分器本身是 domain.ScoreAgents（纯函数、可解释）；这里只负责取统计与拼响应。

const routeStatsLimit = 400
const backtestStatsLimit = 200

// statsBundle 是一次统计的结果：要么拿到数据，要么带一条跳过原因。
type statsBundle struct {
	Stats *domain.AgentStats
	Tasks []string
	Skip  string
}

func (s *Server) collectStats(root, agent string, limit int) statsBundle {
	payload, err := s.collectTurns(root, agent, limit, "")
	if err != nil {
		var coded *codes.Error
		if asCoded(err, &coded) {
			return statsBundle{Skip: coded.Message}
		}
		return statsBundle{Skip: err.Error()}
	}

	steps, files, failures, replies := 0, 0, 0, 0
	tasks := make([]string, 0, len(payload.Turns))
	for _, turn := range payload.Turns {
		steps += len(turn.Steps)
		files += turn.FileCount
		failures += turn.Failures
		for _, step := range turn.Steps {
			if step.Kind == domain.KindReply {
				replies++
			}
		}
		if turn.UserInput.Summary != "" {
			tasks = append(tasks, turn.UserInput.Summary)
		}
	}

	return statsBundle{
		Stats: &domain.AgentStats{
			Agent: agent, Turns: len(payload.Turns), Steps: steps,
			Files: files, Failures: failures, Replies: replies,
		},
		Tasks: tasks,
	}
}

func (s *Server) handleRoute(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	root, err := s.resolveWorkspace(u)
	if err != nil {
		writeCodedError(w, err)
		return
	}
	task := u.Query().Get("task")

	stats := make([]domain.AgentStats, 0, len(allAgents))
	skipped := make([]Skipped, 0, 2)
	for _, agent := range allAgents {
		bundle := s.collectStats(root, agent, routeStatsLimit)
		if bundle.Stats == nil {
			skipped = append(skipped, Skipped{Agent: agent, Reason: bundle.Skip})
			continue
		}
		stats = append(stats, *bundle.Stats)
	}

	scores := domain.ScoreAgents(stats, task)
	var recommendation *string
	if len(scores) > 0 {
		top := scores[0].Agent
		recommendation = &top
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "task": task,
		"recommendation": recommendation,
		"scores":         scores,
		"skipped":        skipped,
		"note":           "基于本地历史会话的启发式打分，样本不足时仅供参考",
	})
}

type backtestAgent struct {
	Agent   string  `json:"agent"`
	Total   int     `json:"total"`
	Matched int     `json:"matched"`
	Rate    float64 `json:"rate"`
}

func (s *Server) handleRouteBacktest(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	root, err := s.resolveWorkspace(u)
	if err != nil {
		writeCodedError(w, err)
		return
	}

	stats := make([]domain.AgentStats, 0, len(allAgents))
	tasksByAgent := make(map[string][]string, len(allAgents))
	agentOrder := make([]string, 0, len(allAgents))
	for _, agent := range allAgents {
		bundle := s.collectStats(root, agent, backtestStatsLimit)
		if bundle.Stats == nil {
			continue
		}
		stats = append(stats, *bundle.Stats)
		tasksByAgent[agent] = bundle.Tasks
		agentOrder = append(agentOrder, agent)
	}

	// 只有一个候选时「命中率」恒为 1，不含任何区分度信息，必须显式拒绝给指标
	if len(stats) < 2 {
		agents := make([]string, 0, len(stats))
		for _, item := range stats {
			agents = append(agents, item.Agent)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "evaluable": false,
			"reason": "只有 " + strconv.Itoa(len(stats)) + " 个工具具备历史数据，无法评估区分度",
			"agents": agents,
		})
		return
	}

	perAgent := make([]backtestAgent, 0, len(agentOrder))
	total, matched := 0, 0
	for _, agent := range agentOrder {
		tasks := tasksByAgent[agent]
		hit := 0
		for _, task := range tasks {
			scores := domain.ScoreAgents(stats, task)
			if len(scores) > 0 && scores[0].Agent == agent {
				hit++
			}
		}
		total += len(tasks)
		matched += hit
		rate := 0.0
		if len(tasks) > 0 {
			rate = domain.Round3(float64(hit) / float64(len(tasks)))
		}
		perAgent = append(perAgent, backtestAgent{Agent: agent, Total: len(tasks), Matched: hit, Rate: rate})
	}

	overall := 0.0
	if total > 0 {
		overall = domain.Round3(float64(matched) / float64(total))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "evaluable": true, "overall": overall, "sample": total, "perAgent": perAgent,
		"note": "用各工具自己的历史任务文本回测同一打分器，属样本内评估，偏乐观；仅用于判断打分器是否完全失去区分度",
	})
}
