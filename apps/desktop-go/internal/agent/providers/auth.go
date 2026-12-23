package providers

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const authStoreVersion = 1

// SavedCredential 是单个提供商在 auth.json 中保存的凭据（与 providers.json 分离）。
type SavedCredential struct {
	APIKey string `json:"apiKey,omitempty"`
}

// SavedAuth 是 ~/.baton/harness/auth.json 的内容。
//
// 参考 Codex 将 provider 传输配置与凭据分离：providers.json 只保存 baseUrl/模型/
// 环境变量名/请求头等非敏感配置；本文件仅保存本地填写的密钥，权限 0600。
type SavedAuth struct {
	Version     int                        `json:"version"`
	Credentials map[string]SavedCredential `json:"credentials,omitempty"`
}

// AuthPath 返回默认凭据文件路径（~/.baton/harness/auth.json）。
func AuthPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".baton", "harness", "auth.json")
}

func (m *Manager) authPath() string {
	if strings.TrimSpace(m.AuthPath) != "" {
		return m.AuthPath
	}
	if strings.TrimSpace(m.Path) != "" {
		return filepath.Join(filepath.Dir(m.Path), "auth.json")
	}
	home := m.homeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".baton", "harness", "auth.json")
}

func (m *Manager) loadAuth() (SavedAuth, []string) {
	auth := SavedAuth{Version: authStoreVersion, Credentials: map[string]SavedCredential{}}
	path := m.authPath()
	if path == "" {
		return auth, []string{"无法定位用户目录，凭据不会持久化"}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return auth, nil
		}
		return auth, []string{"读取 auth.json 失败: " + err.Error()}
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return auth, nil
	}
	if err := json.Unmarshal(raw, &auth); err != nil {
		return SavedAuth{Version: authStoreVersion, Credentials: map[string]SavedCredential{}},
			[]string{"auth.json 损坏，已按无本地凭据处理: " + err.Error()}
	}
	auth.Version = authStoreVersion
	if auth.Credentials == nil {
		auth.Credentials = map[string]SavedCredential{}
	}
	return auth, nil
}

func (m *Manager) saveAuth(auth SavedAuth) error {
	path := m.authPath()
	if path == "" {
		return errors.New("无法定位用户目录")
	}
	auth.Version = authStoreVersion
	cleaned := make(map[string]SavedCredential, len(auth.Credentials))
	for id, cred := range auth.Credentials {
		id = strings.TrimSpace(id)
		key := strings.TrimSpace(cred.APIKey)
		if id != "" && key != "" {
			cleaned[id] = SavedCredential{APIKey: key}
		}
	}
	if len(cleaned) == 0 {
		auth.Credentials = nil
	} else {
		auth.Credentials = cleaned
	}
	return writeJSONAtomic(path, auth, 0o600)
}
