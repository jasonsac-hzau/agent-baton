// Package providers 实现 Harness 的多来源模型配置：内置 provider 预设、环境变量/外部 CLI 配置
// 自动检测、本地设置持久化、按 provider::model 路由到 OpenAI-compatible / Anthropic 适配器，
// 以及 API key 余额 / 订阅计划下次刷新时间查询。
//
// 预设清单与模型 id 参考 ZCode builtin provider config（config/provider/zcode-builtin.json，
// revision 53）；环境变量与外部配置导入参考 ZCode docs/settings-sync-provider-import.md；
// 订阅/限额头解析参考 Codex RateLimitSnapshot 与 ZCode quota reset 解析。
package providers

// Preset 描述一个内置模型提供商。
type Preset struct {
	ID           string
	Label        string
	Kind         string // openai-compatible | anthropic
	BaseURL      string
	BaseEnv      string
	KeyEnvs      []string
	Models       []string
	DefaultModel string
	// BalanceProbe 指定余额查询方式：deepseek / openrouter / generic / none
	BalanceProbe string
}

var presets = []Preset{
	{
		ID: "baton", Label: "Baton 环境变量", Kind: "openai-compatible",
		BaseURL: "https://api.openai.com/v1", BaseEnv: "BATON_HARNESS_BASE_URL",
		KeyEnvs: []string{"BATON_HARNESS_API_KEY"}, BalanceProbe: "none",
	},
	{
		ID: "openai", Label: "OpenAI", Kind: "openai-compatible",
		BaseURL: "https://api.openai.com/v1", BaseEnv: "OPENAI_BASE_URL",
		KeyEnvs: []string{"OPENAI_API_KEY"},
		Models: []string{
			"gpt-6-astra", "gpt-5.6-terra", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-luna",
			"gpt-5.6-sol", "gpt-5.6-luna", "gpt-5.6", "gpt-5.2-codex", "gpt-4.1", "gpt-4o",
		},
		DefaultModel: "gpt-6-astra", BalanceProbe: "none",
	},
	{
		ID: "anthropic", Label: "Anthropic", Kind: "anthropic",
		BaseURL: "https://api.anthropic.com/v1", BaseEnv: "ANTHROPIC_BASE_URL",
		KeyEnvs: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"},
		Models: []string{
			"claude-fable-5-1", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5",
			"claude-fable-5", "claude-opus-5", "claude-sonnet-5", "claude-haiku-4-5-20251001",
		},
		DefaultModel: "claude-fable-5-1", BalanceProbe: "none",
	},
	{
		ID: "deepseek", Label: "DeepSeek", Kind: "openai-compatible",
		BaseURL: "https://api.deepseek.com/v1", BaseEnv: "DEEPSEEK_BASE_URL",
		KeyEnvs:      []string{"DEEPSEEK_API_KEY"},
		Models:       []string{"deepseek-chat", "deepseek-reasoner", "deepseek-v4-pro", "deepseek-flash"},
		DefaultModel: "deepseek-chat", BalanceProbe: "deepseek",
	},
	{
		ID: "zai", Label: "Z.ai API", Kind: "openai-compatible",
		BaseURL: "https://api.z.ai/api/paas/v4", BaseEnv: "ZAI_BASE_URL",
		KeyEnvs: []string{"ZAI_API_KEY", "ZHIPU_API_KEY", "ZHIPUAI_API_KEY"},
		Models: []string{
			"GLM-5.4", "GLM-5.3", "GLM-5.3-Flash", "glm-5.3-flashx", "GLM-5V-Turbo",
			"GLM-5.1", "GLM-5.1-Highspeed", "GLM-5", "GLM-5-Turbo", "GLM-4.7",
			"GLM-4.6", "GLM-4.5-Air", "GLM-4.5",
		},
		DefaultModel: "GLM-5.4", BalanceProbe: "none",
	},
	{
		ID: "bigmodel", Label: "BigModel（智谱）", Kind: "openai-compatible",
		BaseURL: "https://open.bigmodel.cn/api/paas/v4", BaseEnv: "BIGMODEL_BASE_URL",
		KeyEnvs: []string{"BIGMODEL_API_KEY", "ZHIPUAI_API_KEY", "ZHIPU_API_KEY"},
		Models: []string{
			"GLM-5.4", "GLM-5.3", "GLM-5.3-Flash", "GLM-5V-Turbo", "GLM-5.1",
			"GLM-5", "GLM-4.7", "GLM-4.6", "GLM-4.5-Air", "GLM-4.5",
		},
		DefaultModel: "GLM-5.4", BalanceProbe: "none",
	},
	{
		ID: "kimi", Label: "Kimi（Moonshot）", Kind: "openai-compatible",
		BaseURL: "https://api.moonshot.cn/v1", BaseEnv: "MOONSHOT_BASE_URL",
		KeyEnvs: []string{"MOONSHOT_API_KEY", "KIMI_API_KEY"},
		Models: []string{
			"kimi-k3.1-pro", "kimi-k3", "kimi-k2.7-code", "kimi-k2.6",
			"kimi-for-coding", "kimi-k2.7-code-highspeed",
		},
		DefaultModel: "kimi-k3.1-pro", BalanceProbe: "none",
	},
	{
		ID: "minimax", Label: "MiniMax", Kind: "anthropic",
		BaseURL: "https://api.minimaxi.com/anthropic", BaseEnv: "MINIMAX_BASE_URL",
		KeyEnvs:      []string{"MINIMAX_API_KEY"},
		Models:       []string{"MiniMax-M4", "MiniMax-M3.1-Flash", "MiniMax-M3", "MiniMax-M2.7", "MiniMax-M2.5"},
		DefaultModel: "MiniMax-M4", BalanceProbe: "none",
	},
	{
		ID: "qwen", Label: "阿里云百炼（DashScope）", Kind: "openai-compatible",
		BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", BaseEnv: "DASHSCOPE_BASE_URL",
		KeyEnvs: []string{"DASHSCOPE_API_KEY", "QWEN_API_KEY"},
		Models: []string{
			"qwen3.8-max", "qwen3.8-flash", "qwen3.7-max", "qwen3.7-plus",
			"qwen3.7-flash", "qwen3.6-plus", "qwen3.6-flash",
		},
		DefaultModel: "qwen3.8-max", BalanceProbe: "none",
	},
	{
		ID: "openrouter", Label: "OpenRouter", Kind: "openai-compatible",
		BaseURL: "https://openrouter.ai/api/v1", BaseEnv: "OPENROUTER_BASE_URL",
		KeyEnvs: []string{"OPENROUTER_API_KEY"},
		Models: []string{
			"minimax/minimax-m4", "minimax/minimax-m3.1-flash", "moonshotai/kimi-k3.1-pro",
			"anthropic/claude-fable-5.1", "openai/gpt-6-astra", "deepseek/deepseek-v4-pro",
			"z-ai/glm-5.3", "moonshotai/kimi-k3",
		},
		DefaultModel: "minimax/minimax-m4", BalanceProbe: "openrouter",
	},
	{
		ID: "opencode-go", Label: "OpenCode Go", Kind: "openai-compatible",
		BaseURL: "https://opencode.ai/zen/go/v1", BaseEnv: "OPENCODE_GO_BASE_URL",
		KeyEnvs: []string{"OPENCODE_API_KEY", "OPENCODE_GO_API_KEY"},
		Models: []string{
			"deepseek-v4.1-flash", "deepseek-v4-pro", "glm-5.3", "grok-4.7", "glm-5.3-flash",
			"gpt-5.6-luna", "gpt-6-luna", "claude-haiku-5-5", "kimi-k3", "mimo-v2.6-flash",
			"mimo-v2.6-pro", "minimax-m3", "minimax-m3.1-flash", "qwen3.8-max", "qwen3.8-flash",
			"qwen3.7-plus", "kimi-k3.1-pro", "iceman-contributor-free", "gemini-4-argon", "hy4",
			"qwen4-max", "longcat-2.5", "step-5", "hy4-flash", "beam-contributor", "glm-5.4",
			"minimax-m4", "subq-savant-1.4-free", "muse-ember-1.1", "deepseek-v4.1-flash-fast",
			"glm-5.3-fast", "kimi-k3.1-pro-fast",
		},
		DefaultModel: "deepseek-v4.1-flash", BalanceProbe: "opencode-go",
	},
	{
		ID: "gemini", Label: "Google Gemini", Kind: "openai-compatible",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", BaseEnv: "GEMINI_BASE_URL",
		KeyEnvs:      []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
		Models:       []string{"gemini-4-carbon", "gemini-4-neon", "gemini-4-hydrogen", "gemini-4-argon"},
		DefaultModel: "gemini-4-carbon", BalanceProbe: "none",
	},
	{
		ID: "siliconflow", Label: "硅基流动（SiliconFlow）", Kind: "openai-compatible",
		BaseURL: "https://api.siliconflow.cn/v1", BaseEnv: "SILICONFLOW_BASE_URL",
		KeyEnvs: []string{"SILICONFLOW_API_KEY"},
		Models: []string{
			"zai-org/GLM-5.3", "deepseek-ai/DeepSeek-V4-Flash", "moonshotai/Kimi-K2.7-Code",
		},
		DefaultModel: "zai-org/GLM-5.3", BalanceProbe: "none",
	},
	{
		ID: "xai", Label: "xAI", Kind: "openai-compatible",
		BaseURL: "https://api.x.ai/v1", BaseEnv: "XAI_BASE_URL",
		KeyEnvs:      []string{"XAI_API_KEY"},
		Models:       []string{"grok-4.7", "grok-4.6", "grok-4.3", "grok-build-0.1"},
		DefaultModel: "grok-4.7", BalanceProbe: "none",
	},
}

// Presets 返回内置预设的副本。
func Presets() []Preset {
	out := make([]Preset, len(presets))
	copy(out, presets)
	return out
}

func presetByID(id string) (Preset, bool) {
	for _, preset := range presets {
		if preset.ID == id {
			return preset, true
		}
	}
	return Preset{}, false
}
