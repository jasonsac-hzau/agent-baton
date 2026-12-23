package providers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"baton/internal/agent/provider"
)

// ModelMeta 是单个模型的元数据覆盖（参考 Codex ModelInfo：上下文/输出能力）。
type ModelMeta struct {
	DisplayName     string `json:"displayName,omitempty"`
	ContextWindow   int    `json:"contextWindow,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
}

// ModelInfo 是返回给前端与运行时解析的模型目录条目。
type ModelInfo struct {
	Slug            string `json:"slug"`
	DisplayName     string `json:"displayName,omitempty"`
	ContextWindow   int    `json:"contextWindow,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
	Source          string `json:"source"` // preset | config | synthetic
}

// SavedProvider 是用户持久化的提供商传输/模型配置（不保存明文凭据）。
type SavedProvider struct {
	ID                 string               `json:"id"`
	Label              string               `json:"label,omitempty"`
	Kind               string               `json:"kind,omitempty"`
	BaseURL            string               `json:"baseUrl,omitempty"`
	Models             []string             `json:"models,omitempty"`
	Model              string               `json:"model,omitempty"`
	EnvKey             string               `json:"envKey,omitempty"`
	EnvKeyInstructions string               `json:"envKeyInstructions,omitempty"`
	Headers            map[string]string    `json:"headers,omitempty"`
	EnvHeaders         map[string]string    `json:"envHeaders,omitempty"`
	TimeoutMs          int                  `json:"timeoutMs,omitempty"`
	ModelMeta          map[string]ModelMeta `json:"modelMeta,omitempty"`
	// APIKey 仅用于读取旧版 v1 providers.json；保存时会被清空并迁移到 auth.json。
	APIKey string `json:"apiKey,omitempty"`
}

// SavedConfig 是 ~/.baton/harness/providers.json 的内容（版本 2，不含明文 key）。
type SavedConfig struct {
	Version        int             `json:"version"`
	ActiveProvider string          `json:"activeProvider,omitempty"`
	ActiveModel    string          `json:"activeModel,omitempty"`
	Providers      []SavedProvider `json:"providers,omitempty"`
}

// CredentialPatch 是独立写入 auth.json 的凭据更新请求。
type CredentialPatch struct {
	ProviderID string  `json:"providerId,omitempty"`
	APIKey     *string `json:"apiKey,omitempty"`
	Clear      bool    `json:"clear,omitempty"`
}

// ProviderPatch 是更新请求里的提供商传输/模型配置块。
type ProviderPatch struct {
	ID                 string               `json:"id"`
	Label              string               `json:"label,omitempty"`
	Kind               string               `json:"kind,omitempty"`
	BaseURL            *string              `json:"baseUrl,omitempty"`
	Models             []string             `json:"models,omitempty"`
	Model              string               `json:"model,omitempty"`
	EnvKey             *string              `json:"envKey,omitempty"`
	EnvKeyInstructions *string              `json:"envKeyInstructions,omitempty"`
	Headers            map[string]string    `json:"headers,omitempty"`
	EnvHeaders         map[string]string    `json:"envHeaders,omitempty"`
	TimeoutMs          *int                 `json:"timeoutMs,omitempty"`
	ModelMeta          map[string]ModelMeta `json:"modelMeta,omitempty"`
	// APIKey / ClearKey 为旧版兼容字段，服务端会转成 auth.json 的凭据更新。
	APIKey   *string `json:"apiKey,omitempty"`
	ClearKey bool    `json:"clearKey,omitempty"`
}

// UpdateRequest 是 PUT /harness/config 的请求体。
type UpdateRequest struct {
	ActiveProvider string           `json:"activeProvider,omitempty"`
	ActiveModel    string           `json:"activeModel,omitempty"`
	Provider       *ProviderPatch   `json:"provider,omitempty"`
	Credential     *CredentialPatch `json:"credential,omitempty"`
}

// ProviderState 是返回给前端的提供商状态（不含明文 key）。
type ProviderState struct {
	ID                 string            `json:"id"`
	Label              string            `json:"label"`
	Kind               string            `json:"kind"`
	BaseURL            string            `json:"baseUrl"`
	Models             []string          `json:"models"`
	SelectedModel      string            `json:"selectedModel"`
	EnvKey             string            `json:"envKey,omitempty"`
	DefaultEnvKey      string            `json:"defaultEnvKey,omitempty"`
	EnvKeyInstructions string            `json:"envKeyInstructions,omitempty"`
	Headers            map[string]string `json:"headers,omitempty"`
	EnvHeaders         map[string]string `json:"envHeaders,omitempty"`
	TimeoutMs          int               `json:"timeoutMs,omitempty"`
	CredentialSaved    bool              `json:"credentialSaved"`
	KeyConfigured      bool              `json:"keyConfigured"`
	KeySource          string            `json:"keySource"`
	KeyMasked          string            `json:"keyMasked,omitempty"`
	ModelCatalog       []ModelInfo       `json:"modelCatalog,omitempty"`
	IsCustom           bool              `json:"isCustom"`
	Active             bool              `json:"active"`
}

// Catalog 是配置总览（GET /harness/config 的 data）。
type Catalog struct {
	ActiveProvider string          `json:"activeProvider"`
	ActiveModel    string          `json:"activeModel"`
	Providers      []ProviderState `json:"providers"`
	Warnings       []string        `json:"warnings,omitempty"`
}

// Resolved 是路由到具体适配器所需的运行时配置（含明文 key，仅后端内部使用）。
type Resolved struct {
	ProviderID   string
	Label        string
	Kind         string
	BaseURL      string
	APIKey       string
	KeySource    string
	Model        string
	BalanceProbe string
	IsCustom     bool
	Headers      map[string]string
	EnvHeaders   map[string]string
	TimeoutMs    int
}

type runtimeProvider struct {
	state        ProviderState
	apiKey       string
	balanceProbe string
	isCustom     bool
	keyEnvs      []string
	headers      map[string]string
	envHeaders   map[string]string
	timeoutMs    int
	modelMeta    map[string]ModelMeta
	preset       *Preset
}

func (rt *runtimeProvider) ensureModel(model string) {
	model = strings.TrimSpace(model)
	if model == "" || containsFold(rt.state.Models, model) {
		return
	}
	rt.state.Models = append(rt.state.Models, model)
	info := ModelInfo{Slug: model, Source: "synthetic"}
	if rt.preset != nil && containsFold(rt.preset.Models, model) {
		info.Source = "preset"
	}
	if _, value, ok := modelMetaFor(rt.modelMeta, model); ok {
		info.Source = "config"
		info.DisplayName = value.DisplayName
		info.ContextWindow = value.ContextWindow
		info.MaxOutputTokens = value.MaxOutputTokens
	}
	rt.state.ModelCatalog = append(rt.state.ModelCatalog, info)
}

type externalAuth struct {
	openaiKey     string
	openaiSource  string
	anthropicKey  string
	anthropicBase string
}

// Manager 管理 provider 配置、自动检测、路由调用与账户信息。
type Manager struct {
	// Path 为空时动态取 ~/.baton/harness/providers.json（便于测试改 HOME）。
	Path string
	// AuthPath 为空时取与 Path 同目录的 auth.json（默认 ~/.baton/harness/auth.json）。
	AuthPath string
	// Getenv/HomeDir/Now/HTTPClient 可在测试中注入。
	Getenv     func(string) string
	HomeDir    func() (string, error)
	Now        func() time.Time
	HTTPClient *http.Client
	MaxRetries int
	RetryDelay time.Duration

	mu          sync.Mutex
	rateMu      sync.Mutex
	rateLimits  map[string]*provider.RateLimits
	quotaResets map[string]string
}

// NewManager 构造 Manager（默认读取环境变量与 ~/.baton/harness/providers.json）。
func NewManager() *Manager {
	return &Manager{
		Getenv: os.Getenv, HomeDir: os.UserHomeDir, Now: time.Now,
		HTTPClient: &http.Client{}, rateLimits: map[string]*provider.RateLimits{},
		quotaResets: map[string]string{},
	}
}

func (m *Manager) getenv(key string) string {
	if m.Getenv != nil {
		return strings.TrimSpace(m.Getenv(key))
	}
	return strings.TrimSpace(os.Getenv(key))
}

func (m *Manager) homeDir() string {
	homeFn := m.HomeDir
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	home, err := homeFn()
	if err != nil {
		return ""
	}
	return home
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) configPath() string {
	if strings.TrimSpace(m.Path) != "" {
		return m.Path
	}
	home := m.homeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".baton", "harness", "providers.json")
}

// ConfigPath 返回默认配置文件路径（~/.baton/harness/providers.json）。
func ConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".baton", "harness", "providers.json")
}

func (m *Manager) loadSaved() (SavedConfig, []string) {
	cfg := SavedConfig{Version: 2}
	path := m.configPath()
	if path == "" {
		return cfg, []string{"无法定位用户目录，配置不会持久化"}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, []string{"读取 providers.json 失败: " + err.Error()}
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return cfg, nil
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return SavedConfig{Version: 2}, []string{"providers.json 损坏，已按空配置处理: " + err.Error()}
	}
	cfg.Version = 2
	return cfg, nil
}

func writeJSONAtomic(path string, value any, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".baton-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	_ = tmp.Chmod(mode) // Windows 上基本无效但不阻断保存
	if _, err := tmp.Write(body); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func (m *Manager) saveSaved(cfg SavedConfig) error {
	path := m.configPath()
	if path == "" {
		return errors.New("无法定位用户目录")
	}
	cfg.Version = 2
	// providers.json 永不写入明文凭据；旧字段只在读取阶段兼容。
	for i := range cfg.Providers {
		cfg.Providers[i].APIKey = ""
		cfg.Providers[i].Headers = cleanStringMap(cfg.Providers[i].Headers)
		cfg.Providers[i].EnvHeaders = cleanStringMap(cfg.Providers[i].EnvHeaders)
		cfg.Providers[i].ModelMeta = cleanModelMeta(cfg.Providers[i].ModelMeta)
	}
	return writeJSONAtomic(path, cfg, 0o600)
}

func (m *Manager) readExternalAuth() externalAuth {
	out := externalAuth{}
	home := m.homeDir()
	if home == "" {
		return out
	}
	codexDir := m.getenv("CODEX_HOME")
	if codexDir == "" {
		codexDir = filepath.Join(home, ".codex")
	}
	if raw, err := os.ReadFile(filepath.Join(codexDir, "auth.json")); err == nil {
		var payload struct {
			OpenAIAPIKey string `json:"OPENAI_API_KEY"`
		}
		if json.Unmarshal(raw, &payload) == nil && strings.TrimSpace(payload.OpenAIAPIKey) != "" {
			out.openaiKey = strings.TrimSpace(payload.OpenAIAPIKey)
			out.openaiSource = "codex-auth"
		}
	}
	claudeDir := m.getenv("CLAUDE_CONFIG_DIR")
	if claudeDir == "" {
		claudeDir = filepath.Join(home, ".claude")
	}
	if raw, err := os.ReadFile(filepath.Join(claudeDir, "settings.json")); err == nil {
		var payload struct {
			Env map[string]string `json:"env"`
		}
		if json.Unmarshal(raw, &payload) == nil {
			key := strings.TrimSpace(payload.Env["ANTHROPIC_AUTH_TOKEN"])
			if key == "" {
				key = strings.TrimSpace(payload.Env["ANTHROPIC_API_KEY"])
			}
			if key != "" {
				out.anthropicKey = key
				out.anthropicBase = strings.TrimSpace(payload.Env["ANTHROPIC_BASE_URL"])
			}
		}
	}
	return out
}

// MaskKey 隐藏 API key 明文，仅保留首 3 尾 4。
func MaskKey(key string) string {
	runes := []rune(strings.TrimSpace(key))
	if len(runes) == 0 {
		return ""
	}
	if len(runes) <= 8 {
		return strings.Repeat("•", len(runes))
	}
	return string(runes[:3]) + "…" + string(runes[len(runes)-4:])
}

func cleanModelList(models []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(models))
	for _, raw := range models {
		model := strings.TrimSpace(raw)
		if model == "" {
			continue
		}
		key := strings.ToLower(model)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, model)
	}
	return out
}

func cleanStringMap(input map[string]string) map[string]string {
	if len(input) == 0 {
		return nil
	}
	out := make(map[string]string, len(input))
	for rawKey, rawValue := range input {
		key := strings.TrimSpace(rawKey)
		value := strings.TrimSpace(rawValue)
		if key == "" || value == "" {
			continue
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func copyStringMap(input map[string]string) map[string]string {
	if len(input) == 0 {
		return nil
	}
	out := make(map[string]string, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func cleanModelMeta(input map[string]ModelMeta) map[string]ModelMeta {
	if len(input) == 0 {
		return nil
	}
	out := make(map[string]ModelMeta, len(input))
	for rawModel, rawMeta := range input {
		model := strings.TrimSpace(rawModel)
		if model == "" {
			continue
		}
		meta := ModelMeta{
			DisplayName:     strings.TrimSpace(rawMeta.DisplayName),
			ContextWindow:   rawMeta.ContextWindow,
			MaxOutputTokens: rawMeta.MaxOutputTokens,
		}
		if meta.ContextWindow < 0 {
			meta.ContextWindow = 0
		}
		if meta.MaxOutputTokens < 0 {
			meta.MaxOutputTokens = 0
		}
		if meta.DisplayName == "" && meta.ContextWindow == 0 && meta.MaxOutputTokens == 0 {
			continue
		}
		out[model] = meta
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func modelMetaFor(meta map[string]ModelMeta, model string) (string, ModelMeta, bool) {
	for key, value := range meta {
		if strings.EqualFold(strings.TrimSpace(key), strings.TrimSpace(model)) {
			return key, value, true
		}
	}
	return "", ModelMeta{}, false
}

func buildModelCatalog(models []string, meta map[string]ModelMeta, preset *Preset) []ModelInfo {
	if len(models) == 0 {
		return nil
	}
	out := make([]ModelInfo, 0, len(models))
	for _, model := range models {
		info := ModelInfo{Slug: model, Source: "synthetic"}
		if preset != nil && containsFold(preset.Models, model) {
			info.Source = "preset"
		}
		if _, value, ok := modelMetaFor(meta, model); ok {
			info.Source = "config"
			info.DisplayName = value.DisplayName
			info.ContextWindow = value.ContextWindow
			info.MaxOutputTokens = value.MaxOutputTokens
		}
		out = append(out, info)
	}
	return out
}

func defaultEnvKey(preset *Preset) string {
	if preset == nil || len(preset.KeyEnvs) == 0 {
		return ""
	}
	return preset.KeyEnvs[0]
}

func effectiveEnvKeys(preset *Preset, configured string) []string {
	if key := strings.TrimSpace(configured); key != "" {
		return []string{key}
	}
	if preset == nil {
		return nil
	}
	return append([]string(nil), preset.KeyEnvs...)
}

var (
	providerEnvPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	headerNamePattern  = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
)

func validateEnvName(name, field string) error {
	if name == "" {
		return nil
	}
	if !providerEnvPattern.MatchString(name) {
		return fmt.Errorf("%s 非法：%q（需为合法环境变量名）", field, name)
	}
	return nil
}

func validateHeaders(headers map[string]string, envRefs bool) (map[string]string, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(headers))
	for rawKey, rawValue := range headers {
		key := strings.TrimSpace(rawKey)
		value := strings.TrimSpace(rawValue)
		if key == "" {
			if value == "" {
				continue
			}
			return nil, errors.New("请求头名称不能为空")
		}
		if !headerNamePattern.MatchString(key) {
			return nil, fmt.Errorf("请求头名称非法：%q", key)
		}
		if value == "" {
			if envRefs {
				return nil, fmt.Errorf("请求头 %s 缺少环境变量名", key)
			}
			continue
		}
		if envRefs {
			if err := validateEnvName(value, "envHeaders."+key); err != nil {
				return nil, err
			}
			// 保持值为环境变量名（不 trim 原值以外内容）。
		} else if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("请求头 %s 的值不能包含换行", key)
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func validateModelMeta(meta map[string]ModelMeta) error {
	for model, item := range meta {
		if strings.TrimSpace(model) == "" {
			return errors.New("modelMeta 的模型名不能为空")
		}
		if item.ContextWindow < 0 || item.MaxOutputTokens < 0 {
			return errors.New("modelMeta 的上下文窗口/最大输出不能为负数")
		}
		if item.ContextWindow > 0 && item.MaxOutputTokens >= item.ContextWindow {
			return fmt.Errorf("模型 %s 的最大输出必须小于上下文窗口", model)
		}
	}
	return nil
}

func (m *Manager) snapshot() (Catalog, map[string]*runtimeProvider, []string) {
	saved, warnings := m.loadSaved()
	auth, authWarnings := m.loadAuth()
	warnings = append(warnings, authWarnings...)
	external := m.readExternalAuth()

	savedByID := map[string]SavedProvider{}
	for _, sp := range saved.Providers {
		id := strings.TrimSpace(sp.ID)
		if id == "" {
			continue
		}
		sp.ID = id
		savedByID[id] = sp
	}
	presetIDs := map[string]bool{}
	runtimes := make([]*runtimeProvider, 0, len(presets)+len(saved.Providers))
	rawByID := map[string]*runtimeProvider{}

	build := func(preset *Preset, sp SavedProvider) *runtimeProvider {
		id := sp.ID
		if preset != nil {
			id = preset.ID
		}
		kind := sp.Kind
		if kind != "openai-compatible" && kind != "anthropic" {
			kind = ""
		}
		if kind == "" {
			if preset != nil {
				kind = preset.Kind
			} else {
				kind = "openai-compatible"
			}
		}
		label := strings.TrimSpace(sp.Label)
		if label == "" {
			if preset != nil {
				label = preset.Label
			} else {
				label = id
			}
		}
		baseURL := strings.TrimSpace(sp.BaseURL)
		if baseURL == "" && preset != nil {
			if preset.BaseEnv != "" {
				if envBase := m.getenv(preset.BaseEnv); envBase != "" {
					baseURL = strings.TrimRight(envBase, "/")
				}
			}
			if baseURL == "" && id == "anthropic" && external.anthropicBase != "" {
				baseURL = strings.TrimRight(external.anthropicBase, "/")
			}
			if baseURL == "" {
				baseURL = preset.BaseURL
			}
		}

		models := cleanModelList(sp.Models)
		if len(models) == 0 && preset != nil {
			models = cleanModelList(preset.Models)
		}
		envModel := ""
		if id == "baton" {
			envModel = m.getenv("BATON_HARNESS_MODEL")
			if envModel != "" {
				merged := append([]string{envModel}, models...)
				models = cleanModelList(merged)
			}
		}
		if sp.Model != "" && !containsFold(models, sp.Model) {
			// 允许保存的自定义模型（不在预设列表里）
			models = append(models, sp.Model)
		}

		// 凭据优先级：auth.json 保存的 key > 显式 envKey（或预设环境变量）> 外部 CLI 配置。
		// providers.json 旧版的 apiKey 在迁移前仍可作为本地保存 key 读取。
		savedKey := strings.TrimSpace(auth.Credentials[id].APIKey)
		if savedKey == "" {
			savedKey = strings.TrimSpace(sp.APIKey)
		}
		credentialSaved := savedKey != ""
		envKey := strings.TrimSpace(sp.EnvKey)
		keyEnvs := effectiveEnvKeys(preset, envKey)
		var key, source string
		if credentialSaved {
			key, source = savedKey, "settings"
		} else {
			for _, envName := range keyEnvs {
				if value := m.getenv(envName); value != "" {
					key, source = value, "env:"+envName
					break
				}
			}
			if key == "" && id == "openai" && external.openaiKey != "" {
				key, source = external.openaiKey, external.openaiSource
			}
			if key == "" && id == "anthropic" && external.anthropicKey != "" {
				key, source = external.anthropicKey, "claude-settings"
			}
		}

		headers, err := validateHeaders(sp.Headers, false)
		if err != nil {
			warnings = append(warnings, id+" 的 headers 配置无效，已忽略: "+err.Error())
			headers = cleanStringMap(sp.Headers)
		}
		envHeaders, err := validateHeaders(sp.EnvHeaders, true)
		if err != nil {
			warnings = append(warnings, id+" 的 envHeaders 配置无效，已忽略: "+err.Error())
			envHeaders = cleanStringMap(sp.EnvHeaders)
		}
		timeoutMs := sp.TimeoutMs
		if timeoutMs < 0 || timeoutMs > maxProviderTimeoutMs {
			warnings = append(warnings, fmt.Sprintf("%s 的 timeoutMs 超出范围，已忽略", id))
			timeoutMs = 0
		}
		modelMeta := cleanModelMeta(sp.ModelMeta)

		state := ProviderState{
			ID: id, Label: label, Kind: kind, BaseURL: baseURL, Models: models,
			EnvKey: envKey, DefaultEnvKey: defaultEnvKey(preset), EnvKeyInstructions: strings.TrimSpace(sp.EnvKeyInstructions),
			Headers: copyStringMap(headers), EnvHeaders: copyStringMap(envHeaders), TimeoutMs: timeoutMs,
			CredentialSaved: credentialSaved,
			KeyConfigured:   key != "", KeySource: source, KeyMasked: MaskKey(key),
			ModelCatalog: buildModelCatalog(models, modelMeta, preset),
			IsCustom:     preset == nil,
		}
		if source == "" {
			state.KeySource = "none"
		}
		probe := "none"
		if preset != nil {
			probe = preset.BalanceProbe
		} else {
			probe = "generic"
		}
		return &runtimeProvider{
			state: state, apiKey: key, balanceProbe: probe, isCustom: preset == nil, keyEnvs: keyEnvs,
			headers: copyStringMap(headers), envHeaders: copyStringMap(envHeaders), timeoutMs: timeoutMs,
			modelMeta: modelMeta, preset: preset,
		}
	}

	for index := range presets {
		preset := &presets[index]
		presetIDs[preset.ID] = true
		rt := build(preset, savedByID[preset.ID])
		runtimes = append(runtimes, rt)
		rawByID[rt.state.ID] = rt
	}
	customIDs := make([]string, 0, len(savedByID))
	for id := range savedByID {
		if !presetIDs[id] {
			customIDs = append(customIDs, id)
		}
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		rt := build(nil, savedByID[id])
		runtimes = append(runtimes, rt)
		rawByID[id] = rt
	}

	// 活动提供商：显式配置优先；否则按预设顺序自动选择第一个已配置 key 的提供商。
	activeID := strings.TrimSpace(saved.ActiveProvider)
	if activeID != "" {
		if _, ok := rawByID[activeID]; !ok {
			warnings = append(warnings, "已选择的模型提供商不存在: "+activeID+"，已改为自动检测")
			activeID = ""
		}
	}
	if activeID == "" {
		for _, rt := range runtimes {
			if rt.state.KeyConfigured {
				activeID = rt.state.ID
				break
			}
		}
	}
	activeModel := ""
	for _, rt := range runtimes {
		rt.state.Active = rt.state.ID == activeID
		sp := savedByID[rt.state.ID]
		model := strings.TrimSpace(sp.Model)
		if rt.state.Active {
			if strings.TrimSpace(saved.ActiveModel) != "" {
				model = strings.TrimSpace(saved.ActiveModel)
			} else if model == "" && rt.state.ID == "baton" {
				model = m.getenv("BATON_HARNESS_MODEL")
			}
			if model == "" && presetByIDHasDefault(rt.state.ID) {
				if preset, ok := presetByID(rt.state.ID); ok {
					model = preset.DefaultModel
				}
			}
			if model == "" && len(rt.state.Models) > 0 {
				model = rt.state.Models[0]
			}
			activeModel = model
			if !rt.state.KeyConfigured {
				warnings = append(warnings, rt.state.Label+" 未配置 API key")
			}
			if model == "" {
				warnings = append(warnings, rt.state.Label+" 未选择模型")
			}
		} else if model == "" {
			if preset, ok := presetByID(rt.state.ID); ok {
				model = preset.DefaultModel
			}
			if model == "" && len(rt.state.Models) > 0 {
				model = rt.state.Models[0]
			}
		}
		rt.ensureModel(model)
		rt.state.SelectedModel = model
	}
	catalog := Catalog{ActiveProvider: activeID, ActiveModel: activeModel, Providers: make([]ProviderState, 0, len(runtimes)), Warnings: warnings}
	for _, rt := range runtimes {
		catalog.Providers = append(catalog.Providers, rt.state)
	}
	if activeID == "" {
		catalog.Warnings = append(catalog.Warnings, "未检测到任何模型 API key：请在设置中填写，或配置 OPENAI_API_KEY / ANTHROPIC_API_KEY / DEEPSEEK_API_KEY 等环境变量")
	}
	return catalog, rawByID, warnings
}

func presetByIDHasDefault(id string) bool {
	p, ok := presetByID(id)
	return ok && p.DefaultModel != ""
}

func containsFold(list []string, target string) bool {
	for _, item := range list {
		if strings.EqualFold(item, target) {
			return true
		}
	}
	return false
}

// State 返回当前配置总览（每次调用重新检测环境变量与外部配置）。
func (m *Manager) State() Catalog {
	catalog, _, _ := m.snapshot()
	return catalog
}

var providerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)

const maxProviderTimeoutMs = 600_000

func validateBaseURL(raw string) error {
	lower := strings.ToLower(raw)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return errors.New("baseUrl 必须以 http:// 或 https:// 开头")
	}
	return nil
}

// Update 更新配置并返回最新 Catalog。传输/模型配置写入 providers.json，
// 凭据写入 auth.json；仅允许内置预设或合法 id 的自定义提供商。
func (m *Manager) Update(req UpdateRequest) (Catalog, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	saved, _ := m.loadSaved()
	auth, _ := m.loadAuth()
	authDirty := false
	// 先把旧版 providers.json 中残留的明文 key 迁移到 auth.json。
	for i := range saved.Providers {
		sp := &saved.Providers[i]
		legacy := strings.TrimSpace(sp.APIKey)
		if legacy == "" {
			continue
		}
		if auth.Credentials == nil {
			auth.Credentials = map[string]SavedCredential{}
		}
		if strings.TrimSpace(auth.Credentials[sp.ID].APIKey) == "" {
			auth.Credentials[sp.ID] = SavedCredential{APIKey: legacy}
			authDirty = true
		}
		sp.APIKey = ""
	}

	// 兼容旧版 provider.apiKey / clearKey 字段，统一归一化为独立的 CredentialPatch。
	credPatch := req.Credential
	if credPatch == nil && req.Provider != nil && (req.Provider.APIKey != nil || req.Provider.ClearKey) {
		credPatch = &CredentialPatch{APIKey: req.Provider.APIKey, Clear: req.Provider.ClearKey}
	}
	credProviderID := ""
	if credPatch != nil {
		credProviderID = strings.TrimSpace(credPatch.ProviderID)
		if credProviderID == "" && req.Provider != nil {
			credProviderID = strings.ToLower(strings.TrimSpace(req.Provider.ID))
		}
		if credProviderID == "" {
			return Catalog{}, errors.New("credential.providerId 不能为空")
		}
	}

	activeChanged := false
	if req.Provider != nil {
		patch := req.Provider
		id := strings.ToLower(strings.TrimSpace(patch.ID))
		if !providerIDPattern.MatchString(id) {
			return Catalog{}, fmt.Errorf("提供商 id 非法（需为小写字母/数字/._-，最长 48）: %q", patch.ID)
		}
		preset, isPreset := presetByID(id)
		index := -1
		for i := range saved.Providers {
			if saved.Providers[i].ID == id {
				index = i
				break
			}
		}
		savedProvider := SavedProvider{ID: id}
		if index >= 0 {
			savedProvider = saved.Providers[index]
		}
		if patch.Kind != "" {
			if patch.Kind != "openai-compatible" && patch.Kind != "anthropic" {
				return Catalog{}, errors.New("kind 必须是 openai-compatible 或 anthropic")
			}
			if !isPreset || patch.Kind == preset.Kind {
				savedProvider.Kind = patch.Kind
			}
		}
		if patch.Label != "" {
			savedProvider.Label = strings.TrimSpace(patch.Label)
		} else if !isPreset && savedProvider.Label == "" {
			savedProvider.Label = id
		}
		if patch.BaseURL != nil {
			baseURL := strings.TrimRight(strings.TrimSpace(*patch.BaseURL), "/")
			if baseURL != "" {
				if err := validateBaseURL(baseURL); err != nil {
					return Catalog{}, err
				}
			}
			savedProvider.BaseURL = baseURL
		}
		if !isPreset && index < 0 {
			base := strings.TrimSpace(savedProvider.BaseURL)
			if base == "" {
				return Catalog{}, errors.New("新增自定义提供商需要填写 baseUrl")
			}
		}
		if patch.EnvKey != nil {
			envKey := strings.TrimSpace(*patch.EnvKey)
			if err := validateEnvName(envKey, "envKey"); err != nil {
				return Catalog{}, err
			}
			savedProvider.EnvKey = envKey
		}
		if patch.EnvKeyInstructions != nil {
			savedProvider.EnvKeyInstructions = strings.TrimSpace(*patch.EnvKeyInstructions)
		}
		if patch.Headers != nil {
			headers, err := validateHeaders(patch.Headers, false)
			if err != nil {
				return Catalog{}, err
			}
			savedProvider.Headers = headers
		}
		if patch.EnvHeaders != nil {
			headers, err := validateHeaders(patch.EnvHeaders, true)
			if err != nil {
				return Catalog{}, err
			}
			savedProvider.EnvHeaders = headers
		}
		if patch.TimeoutMs != nil {
			timeout := *patch.TimeoutMs
			if timeout < 0 || timeout > maxProviderTimeoutMs {
				return Catalog{}, fmt.Errorf("timeoutMs 需在 0–%d 之间", maxProviderTimeoutMs)
			}
			savedProvider.TimeoutMs = timeout
		}
		if patch.ModelMeta != nil {
			if err := validateModelMeta(patch.ModelMeta); err != nil {
				return Catalog{}, err
			}
			if savedProvider.ModelMeta == nil {
				savedProvider.ModelMeta = map[string]ModelMeta{}
			}
			for rawModel, rawMeta := range patch.ModelMeta {
				modelName := strings.TrimSpace(rawModel)
				for existing := range savedProvider.ModelMeta {
					if strings.EqualFold(existing, modelName) {
						delete(savedProvider.ModelMeta, existing)
					}
				}
				meta := ModelMeta{
					DisplayName:     strings.TrimSpace(rawMeta.DisplayName),
					ContextWindow:   rawMeta.ContextWindow,
					MaxOutputTokens: rawMeta.MaxOutputTokens,
				}
				if meta.DisplayName == "" && meta.ContextWindow == 0 && meta.MaxOutputTokens == 0 {
					continue
				}
				savedProvider.ModelMeta[modelName] = meta
			}
			savedProvider.ModelMeta = cleanModelMeta(savedProvider.ModelMeta)
		}
		if patch.Models != nil {
			savedProvider.Models = cleanModelList(patch.Models)
		}
		model := strings.TrimSpace(patch.Model)
		if model != "" {
			savedProvider.Model = model
		}
		if !isPreset && savedProvider.Kind == "" {
			savedProvider.Kind = "openai-compatible"
		}
		if index >= 0 {
			saved.Providers[index] = savedProvider
		} else {
			saved.Providers = append(saved.Providers, savedProvider)
		}
		if saved.ActiveProvider == "" {
			saved.ActiveProvider = id
		}
		if saved.ActiveProvider == id && model != "" {
			saved.ActiveModel = model
		}
	}

	if credPatch != nil {
		exists := false
		if _, ok := presetByID(credProviderID); ok {
			exists = true
		}
		for _, sp := range saved.Providers {
			if sp.ID == credProviderID {
				exists = true
				break
			}
		}
		if !exists {
			return Catalog{}, fmt.Errorf("未知模型提供商: %s", credProviderID)
		}
		if credPatch.Clear {
			if _, ok := auth.Credentials[credProviderID]; ok {
				delete(auth.Credentials, credProviderID)
				authDirty = true
			}
		} else if credPatch.APIKey != nil {
			if key := strings.TrimSpace(*credPatch.APIKey); key != "" {
				if auth.Credentials == nil {
					auth.Credentials = map[string]SavedCredential{}
				}
				auth.Credentials[credProviderID] = SavedCredential{APIKey: key}
				authDirty = true
			}
		}
	}

	if requested := strings.TrimSpace(req.ActiveProvider); requested != "" {
		exists := false
		if _, ok := presetByID(requested); ok {
			exists = true
		}
		for _, sp := range saved.Providers {
			if sp.ID == requested {
				exists = true
				break
			}
		}
		if !exists {
			return Catalog{}, fmt.Errorf("未知模型提供商: %s", requested)
		}
		if saved.ActiveProvider != requested {
			activeChanged = true
		}
		saved.ActiveProvider = requested
	}
	if model := strings.TrimSpace(req.ActiveModel); model != "" {
		saved.ActiveModel = model
	} else if activeChanged && (req.Provider == nil || strings.TrimSpace(req.Provider.Model) == "") {
		// 切换提供商但未指定模型：清空活动模型，走该提供商默认模型
		saved.ActiveModel = ""
	}
	if authDirty {
		if err := m.saveAuth(auth); err != nil {
			return Catalog{}, err
		}
	}
	if err := m.saveSaved(saved); err != nil {
		return Catalog{}, err
	}
	catalog, _, _ := m.snapshot()
	return catalog, nil
}

func splitModelRef(providerID, model string) (string, string) {
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if providerID == "" && strings.Contains(model, "::") {
		parts := strings.SplitN(model, "::", 2)
		providerID = strings.TrimSpace(parts[0])
		model = strings.TrimSpace(parts[1])
	}
	return providerID, model
}

// Resolve 解析要使用的提供商/模型/key/baseUrl/传输参数；缺失 key 或模型时返回可读错误。
func (m *Manager) Resolve(providerID, model string) (Resolved, error) {
	return m.resolve(providerID, model, true)
}

func (m *Manager) resolve(providerID, model string, requireModel bool) (Resolved, error) {
	providerID, model = splitModelRef(providerID, model)
	catalog, rawByID, _ := m.snapshot()
	if providerID == "" {
		providerID = catalog.ActiveProvider
	}
	if providerID == "" {
		return Resolved{}, errors.New("未配置模型提供商：请在设置中填写 API key，或配置环境变量（OPENAI_API_KEY / ANTHROPIC_API_KEY / DEEPSEEK_API_KEY 等）")
	}
	rt := rawByID[providerID]
	if rt == nil {
		return Resolved{}, fmt.Errorf("未知模型提供商: %s", providerID)
	}
	if !rt.state.KeyConfigured || rt.apiKey == "" {
		hint := "请在设置中填写 API key"
		if instructions := strings.TrimSpace(rt.state.EnvKeyInstructions); instructions != "" {
			hint = instructions
		} else if len(rt.keyEnvs) > 0 {
			hint = "请在设置中填写 API key，或设置环境变量 " + strings.Join(rt.keyEnvs, " / ")
		}
		return Resolved{}, fmt.Errorf("%s 未配置 API key：%s", rt.state.Label, hint)
	}
	if strings.TrimSpace(rt.state.BaseURL) == "" {
		return Resolved{}, fmt.Errorf("%s 缺少 baseUrl", rt.state.Label)
	}
	if model == "" {
		model = rt.state.SelectedModel
	}
	if model == "" && len(rt.state.Models) > 0 {
		model = rt.state.Models[0]
	}
	if requireModel && model == "" {
		return Resolved{}, fmt.Errorf("%s 未选择模型", rt.state.Label)
	}
	return Resolved{
		ProviderID: rt.state.ID, Label: rt.state.Label, Kind: rt.state.Kind, BaseURL: rt.state.BaseURL,
		APIKey: rt.apiKey, KeySource: rt.state.KeySource, Model: model,
		BalanceProbe: rt.balanceProbe, IsCustom: rt.isCustom,
		Headers: copyStringMap(rt.headers), EnvHeaders: copyStringMap(rt.envHeaders), TimeoutMs: rt.timeoutMs,
	}, nil
}

// ModelLimits 返回指定提供商/模型配置的上下文窗口与最大输出覆盖（0 表示未配置）。
// 供 loop 在启动 turn 时固化本次模型快照，运行中的设置变更不会影响已开始的 turn。
func (m *Manager) ModelLimits(providerID, model string) (contextWindow, maxOutputTokens int) {
	providerID, model = splitModelRef(providerID, model)
	catalog, rawByID, _ := m.snapshot()
	if providerID == "" {
		providerID = catalog.ActiveProvider
	}
	if model == "" {
		model = catalog.ActiveModel
	}
	rt := rawByID[providerID]
	if rt == nil {
		return 0, 0
	}
	for _, info := range rt.state.ModelCatalog {
		if strings.EqualFold(info.Slug, model) {
			return info.ContextWindow, info.MaxOutputTokens
		}
	}
	return 0, 0
}

// RecordRateLimits 记录某提供商最近一次模型响应的限流/订阅快照。
func (m *Manager) RecordRateLimits(providerID string, limits *provider.RateLimits) {
	if providerID == "" || limits == nil {
		return
	}
	m.rateMu.Lock()
	defer m.rateMu.Unlock()
	if m.rateLimits == nil {
		m.rateLimits = map[string]*provider.RateLimits{}
	}
	copied := *limits
	m.rateLimits[providerID] = &copied
}

// RecordQuotaReset 记录额度错误给出的重置时刻（RFC3339）。
func (m *Manager) RecordQuotaReset(providerID, resetAt string) {
	if providerID == "" || strings.TrimSpace(resetAt) == "" {
		return
	}
	m.rateMu.Lock()
	defer m.rateMu.Unlock()
	if m.quotaResets == nil {
		m.quotaResets = map[string]string{}
	}
	m.quotaResets[providerID] = resetAt
}

// LatestRateLimits 返回提供商最近一次限流/订阅快照副本。
func (m *Manager) LatestRateLimits(providerID string) *provider.RateLimits {
	m.rateMu.Lock()
	defer m.rateMu.Unlock()
	item := m.rateLimits[providerID]
	if item == nil {
		return nil
	}
	copied := *item
	return &copied
}

// LatestQuotaReset 返回提供商最近一次额度重置时刻（RFC3339）。
func (m *Manager) LatestQuotaReset(providerID string) string {
	m.rateMu.Lock()
	defer m.rateMu.Unlock()
	return m.quotaResets[providerID]
}
