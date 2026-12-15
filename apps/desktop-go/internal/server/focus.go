package server

import (
	"net/http"
	"net/url"

	"baton/internal/shared/codes"
)

// /api/v1/focus：把目标智能体桌面窗口切到前台。
//
// 剪贴板投递依赖它：复制后双击好友切窗口，再 Ctrl+V。安全约束：只接受白名单
// agent，不接受任意进程名或路径；只做激活，不注入任何输入。

func (s *Server) handleFocus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "只支持 POST", nil)
		return
	}
	body, ok := readJSONBody(r)
	if !ok {
		writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
		return
	}
	agent, _ := body["agent"].(string)
	payload, err := s.Focus(agent)
	if err != nil {
		var coded *codes.Error
		if asCoded(err, &coded) {
			if coded.Message == "不支持的目标智能体" {
				writeError(w, coded.Code, coded.Message, nil)
				return
			}
			// 窗口没开是可预期状态，用 404 让前端能区分「没开」和「切不过去」
			writeErrorStatus(w, http.StatusNotFound, coded.Code, coded.Message, nil)
			return
		}
		writeError(w, codes.Internal, err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// 让 url 引用不被 goimports 清掉（handleFocus 签名保持与其他 handler 一致）
var _ = func(u *url.URL) {}
