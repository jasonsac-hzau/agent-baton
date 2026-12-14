package server

import (
	"net/http"
	"net/url"

	"baton/internal/shared/codes"
	"baton/internal/winfocus"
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
	if _, known := winfocus.Agents[agent]; !known {
		writeError(w, codes.Usage, "不支持的目标智能体", nil)
		return
	}

	hwnd, title, err := winfocus.Find(agent)
	if err != nil {
		// 窗口没开是可预期状态，用 404 让前端能区分「没开」和「切不过去」
		writeErrorStatus(w, http.StatusNotFound, codes.Usage, "未找到 "+agent+" 的窗口", nil)
		return
	}

	if !winfocus.Activate(hwnd) {
		// 切不过去不算失败：已闪动任务栏提示，把标题带回让前端告知用户
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "agent": agent, "title": title, "activated": false,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "agent": agent, "title": title, "activated": true})
}

// 让 url 引用不被 goimports 清掉（handleFocus 签名保持与其他 handler 一致）
var _ = func(u *url.URL) {}
