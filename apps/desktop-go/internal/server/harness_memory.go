package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"baton/internal/agent/memory"
	"baton/internal/shared/codes"
)

// HarnessMemoryDreamPayload 是 POST /harness/memory/dream 的响应。
type HarnessMemoryDreamPayload struct {
	OK     bool               `json:"ok"`
	Report memory.DreamReport `json:"report"`
}

func (s *Server) handleHarnessMemoryDream(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "只支持 POST", nil)
		return
	}
	workspacePath := ""
	useModel := false
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxConfigBodyBytes))
		var body struct {
			Workspace string `json:"workspace"`
			UseModel  bool   `json:"useModel"`
		}
		if err := decoder.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
			return
		}
		workspacePath = strings.TrimSpace(body.Workspace)
		useModel = body.UseModel
	}
	resolved, err := s.resolveHarnessWorkspace(workspacePath)
	if err != nil {
		writeCodedError(w, err)
		return
	}
	opts := memory.DreamOptions{Now: time.Now()}
	if useModel && s.Providers != nil {
		state := s.Providers.State()
		if state.ActiveProvider != "" && state.ActiveModel != "" {
			opts.Proposer = &memory.LLMDreamProposer{
				Provider: s.Providers, ProviderID: state.ActiveProvider, Model: state.ActiveModel, Timeout: 25 * time.Second,
			}
		}
	}
	report, dreamErr := memory.Dream(resolved, opts)
	if dreamErr != nil {
		writeError(w, codes.Internal, "记忆整理失败: "+dreamErr.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, HarnessMemoryDreamPayload{OK: true, Report: report})
}
