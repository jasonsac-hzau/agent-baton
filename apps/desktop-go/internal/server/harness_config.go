package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"baton/internal/agent/providers"
	"baton/internal/shared/codes"
)

// HarnessConfigPayload 是 GET/PUT /harness/config 的响应。
type HarnessConfigPayload struct {
	OK     bool              `json:"ok"`
	Config providers.Catalog `json:"config"`
}

// HarnessAccountPayload 是 GET /harness/account 的响应。
type HarnessAccountPayload struct {
	OK      bool                  `json:"ok"`
	Account providers.AccountInfo `json:"account"`
}

// HarnessDiscoverPayload 是 POST /harness/config/discover 的响应。
type HarnessDiscoverPayload struct {
	OK     bool                     `json:"ok"`
	Result providers.DiscoverResult `json:"result"`
}

const maxConfigBodyBytes = 64 * 1024

func (s *Server) handleHarnessConfig(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if s.Providers == nil {
		writeError(w, codes.Internal, "Harness 模型配置未初始化", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, HarnessConfigPayload{OK: true, Config: s.Providers.State()})
	case http.MethodPut, http.MethodPost:
		defer func() { _ = r.Body.Close() }()
		var req providers.UpdateRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxConfigBodyBytes))
		if err := decoder.Decode(&req); err != nil {
			writeError(w, codes.Usage, "请求体不是合法 JSON: "+err.Error(), nil)
			return
		}
		catalog, err := s.Providers.Update(req)
		if err != nil {
			writeError(w, codes.Usage, err.Error(), nil)
			return
		}
		writeJSON(w, http.StatusOK, HarnessConfigPayload{OK: true, Config: catalog})
	default:
		writeError(w, codes.Usage, "不支持的方法", nil)
	}
}

func (s *Server) handleHarnessConfigDiscover(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if s.Providers == nil {
		writeError(w, codes.Internal, "Harness 模型配置未初始化", nil)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "只支持 POST", nil)
		return
	}
	defer func() { _ = r.Body.Close() }()
	var req providers.DiscoverRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxConfigBodyBytes))
	if err := decoder.Decode(&req); err != nil {
		writeError(w, codes.Usage, "请求体不是合法 JSON: "+err.Error(), nil)
		return
	}
	result, err := s.Providers.Discover(r.Context(), req)
	if err != nil {
		writeError(w, codes.Usage, err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, HarnessDiscoverPayload{OK: true, Result: result})
}

func (s *Server) handleHarnessAccount(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	if s.Providers == nil {
		writeError(w, codes.Internal, "Harness 模型配置未初始化", nil)
		return
	}
	providerID := strings.TrimSpace(u.Query().Get("providerId"))
	account, err := s.Providers.Account(r.Context(), providerID)
	if err != nil {
		writeError(w, codes.Usage, err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, HarnessAccountPayload{OK: true, Account: account})
}
