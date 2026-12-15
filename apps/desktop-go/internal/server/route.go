package server

import (
	"net/http"
	"net/url"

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

func (s *Service) collectStats(root, agent string, limit int) statsBundle {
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
	task := u.Query().Get("task")
	payload, err := s.Route(u.Query().Get("workspace"), task)
	if err != nil {
		writeCodedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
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
	payload, err := s.RouteBacktest(u.Query().Get("workspace"))
	if err != nil {
		writeCodedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}
