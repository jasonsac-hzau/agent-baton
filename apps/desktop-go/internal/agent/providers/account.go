package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"baton/internal/agent/provider"
)

// BalanceInfo 是 API key 余额（DeepSeek / OpenRouter / one-api 兼容中转）。
type BalanceInfo struct {
	Display   string   `json:"display"`
	Amount    *float64 `json:"amount,omitempty"`
	Currency  string   `json:"currency,omitempty"`
	UpdatedAt string   `json:"updatedAt"`
}

// SubscriptionQuota 是订阅计划下的单个额度窗口（如 OpenCode Go 的 5 小时/每周/每月）。
type SubscriptionQuota struct {
	ID               string  `json:"id"`
	Label            string  `json:"label,omitempty"`
	Status           string  `json:"status,omitempty"`
	UsedPercent      float64 `json:"usedPercent"`
	RemainingPercent float64 `json:"remainingPercent"`
	WindowMinutes    int64   `json:"windowMinutes,omitempty"`
	ResetsAt         string  `json:"resetsAt,omitempty"`
}

// SubscriptionInfo 是订阅计划信息：计划类型、下次刷新时间与各窗口额度。
type SubscriptionInfo struct {
	PlanType    string              `json:"planType,omitempty"`
	NextResetAt string              `json:"nextResetAt,omitempty"`
	Note        string              `json:"note,omitempty"`
	Quotas      []SubscriptionQuota `json:"quotas,omitempty"`
}

// AccountInfo 是 GET /harness/account 返回的账户/额度信息。
type AccountInfo struct {
	ProviderID    string            `json:"providerId"`
	ProviderLabel string            `json:"providerLabel"`
	Kind          string            `json:"kind"` // api-key | subscription | unknown
	Balance       *BalanceInfo      `json:"balance,omitempty"`
	Subscription  *SubscriptionInfo `json:"subscription,omitempty"`
	Note          string            `json:"note,omitempty"`
	Error         string            `json:"error,omitempty"`
	UpdatedAt     string            `json:"updatedAt"`
}

// Account 查询提供商的余额 / 订阅下次刷新时间。
// 返回 error 仅表示提供商/key 配置不可用；网络/接口失败放在 AccountInfo.Error/Note 中。
func (m *Manager) Account(ctx context.Context, providerID string) (AccountInfo, error) {
	resolved, err := m.resolve(providerID, "", false)
	if err != nil {
		return AccountInfo{}, err
	}
	now := m.now()
	info := AccountInfo{
		ProviderID: resolved.ProviderID, ProviderLabel: resolved.Label,
		UpdatedAt: now.UTC().Format(time.RFC3339),
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// OpenCode Go 订阅额度：查询 /usage 的 rolling/weekly/monthly 三个窗口。
	if resolved.BalanceProbe == "opencode-go" {
		info.Kind = "subscription"
		sub := &SubscriptionInfo{PlanType: "OpenCode Go", Note: "OpenCode Go 订阅额度"}
		probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		quotas, err := m.probeOpenCodeGoUsage(probeCtx, resolved)
		if err != nil {
			info.Error = err.Error()
		} else if len(quotas) > 0 {
			sub.Quotas = quotas
			sub.NextResetAt = earliestQuotaReset(quotas, now)
		} else {
			sub.Note = "OpenCode Go 未返回额度信息"
		}
		info.Subscription = sub
		return info, nil
	}

	snapshot := m.LatestRateLimits(resolved.ProviderID)
	quotaReset := m.LatestQuotaReset(resolved.ProviderID)

	nextReset := quotaReset
	if snapshot != nil {
		if resetUnix, ok := snapshot.NextResetAt(now); ok {
			nextReset = time.Unix(resetUnix, 0).UTC().Format(time.RFC3339)
		}
	}
	isSubscription := snapshot != nil && (snapshot.IsSubscription || strings.TrimSpace(snapshot.PlanType) != "")
	if isSubscription {
		info.Kind = "subscription"
		sub := &SubscriptionInfo{PlanType: snapshot.PlanType, Note: "额度信息来自模型响应头"}
		if quota := subscriptionQuotaFromWindow("primary", "5 小时", snapshot.Primary); quota != nil {
			sub.Quotas = append(sub.Quotas, *quota)
		}
		if quota := subscriptionQuotaFromWindow("secondary", "每周", snapshot.Secondary); quota != nil {
			sub.Quotas = append(sub.Quotas, *quota)
		}
		if nextReset != "" {
			sub.NextResetAt = nextReset
		} else {
			sub.Note += "；暂未获取到下次刷新时间（发起一次对话或遇到额度限制后可获得）"
		}
		info.Subscription = sub
		return info, nil
	}

	// API key 余额查询
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	balance, note, probeErr := m.probeBalance(probeCtx, resolved)
	if probeErr != nil {
		info.Kind = "api-key"
		info.Error = probeErr.Error()
		if note != "" {
			info.Note = note
		}
	} else if balance != nil {
		info.Kind = "api-key"
		info.Balance = balance
		info.Note = note
	} else {
		info.Kind = "api-key"
		info.Note = note
	}
	if nextReset != "" {
		info.Subscription = &SubscriptionInfo{
			NextResetAt: nextReset, Note: "额度重置时间（来自最近一次额度限制提示）",
		}
	}
	return info, nil
}

func clampPercent(value float64) float64 {
	if value < 0 || value != value {
		return 0
	}
	if value > 100 {
		return 100
	}
	return float64(int(value*10+0.5)) / 10
}

func subscriptionQuotaFromWindow(id, label string, window *provider.RateLimitWindow) *SubscriptionQuota {
	if window == nil {
		return nil
	}
	used := clampPercent(window.UsedPercent)
	q := &SubscriptionQuota{
		ID: id, Label: label, UsedPercent: used, RemainingPercent: clampPercent(100 - used),
		WindowMinutes: window.WindowMinutes,
	}
	if window.ResetsAt > 0 {
		q.ResetsAt = time.Unix(window.ResetsAt, 0).UTC().Format(time.RFC3339)
	}
	return q
}

func earliestQuotaReset(quotas []SubscriptionQuota, now time.Time) string {
	best := ""
	var bestTime time.Time
	for _, quota := range quotas {
		if strings.TrimSpace(quota.ResetsAt) == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, quota.ResetsAt)
		if err != nil || parsed.Before(now.Add(-time.Minute)) {
			continue
		}
		if bestTime.IsZero() || parsed.Before(bestTime) {
			bestTime = parsed
			best = parsed.UTC().Format(time.RFC3339)
		}
	}
	return best
}

func apiEndpoint(baseURL, suffix string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, suffix) {
		return base
	}
	if strings.HasSuffix(base, "/v1") || strings.Contains(base, "/v1/") {
		return base + suffix
	}
	return base + "/v1" + suffix
}

type openCodeMeter struct {
	Status   string  `json:"status"`
	Percent  float64 `json:"percent"`
	ResetsAt string  `json:"resetsAt"`
}

// probeOpenCodeGoUsage 查询 OpenCode Go 订阅额度：rolling/weekly/monthly 三个窗口。
func (m *Manager) probeOpenCodeGoUsage(ctx context.Context, resolved Resolved) ([]SubscriptionQuota, error) {
	endpoint := apiEndpoint(resolved.BaseURL, "/usage")
	var payload struct {
		Usage struct {
			Rolling *openCodeMeter `json:"rolling"`
			Weekly  *openCodeMeter `json:"weekly"`
			Monthly *openCodeMeter `json:"monthly"`
		} `json:"usage"`
	}
	if err := m.getJSON(ctx, endpoint, resolved.APIKey, &payload); err != nil {
		return nil, fmt.Errorf("OpenCode Go 额度查询失败: %w", err)
	}
	specs := []struct {
		id     string
		label  string
		window int64
		meter  *openCodeMeter
	}{
		{"rolling", "5 小时", 300, payload.Usage.Rolling},
		{"weekly", "每周", 7 * 24 * 60, payload.Usage.Weekly},
		{"monthly", "每月", 30 * 24 * 60, payload.Usage.Monthly},
	}
	out := make([]SubscriptionQuota, 0, 3)
	for _, spec := range specs {
		if spec.meter == nil {
			continue
		}
		used := clampPercent(spec.meter.Percent)
		resetAt := strings.TrimSpace(spec.meter.ResetsAt)
		if parsed, err := time.Parse(time.RFC3339, resetAt); err == nil {
			resetAt = parsed.UTC().Format(time.RFC3339)
		}
		out = append(out, SubscriptionQuota{
			ID: spec.id, Label: spec.label, Status: spec.meter.Status,
			UsedPercent: used, RemainingPercent: clampPercent(100 - used),
			WindowMinutes: spec.window, ResetsAt: resetAt,
		})
	}
	return out, nil
}

func (m *Manager) probeBalance(ctx context.Context, resolved Resolved) (*BalanceInfo, string, error) {
	switch resolved.BalanceProbe {
	case "deepseek":
		return m.probeDeepSeek(ctx, resolved)
	case "openrouter":
		return m.probeOpenRouter(ctx, resolved)
	case "generic":
		if resolved.IsCustom {
			return m.probeGenericRelay(ctx, resolved)
		}
		return nil, "该提供商未提供 API key 余额查询接口", nil
	default:
		return nil, "该提供商未提供 API key 余额查询接口", nil
	}
}

func originRoot(baseURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
	return parsed.Scheme + "://" + parsed.Host
}

func (m *Manager) getJSON(ctx context.Context, endpoint, apiKey string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Baton/0.1")
	client := m.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2*1024*1024))
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		message := strings.TrimSpace(string(raw))
		if len(message) > 200 {
			message = message[:200] + "…"
		}
		return fmt.Errorf("HTTP %d: %s", res.StatusCode, message)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("响应不是合法 JSON: %w", err)
	}
	return nil
}

func floatPtr(value float64) *float64 { return &value }

func parseFloatString(raw string) (float64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	return value, err == nil
}

// probeDeepSeek 调用 GET {origin}/user/balance（DeepSeek 官方余额接口）。
func (m *Manager) probeDeepSeek(ctx context.Context, resolved Resolved) (*BalanceInfo, string, error) {
	var payload struct {
		IsAvailable  bool `json:"is_available"`
		BalanceInfos []struct {
			Currency        string `json:"currency"`
			TotalBalance    string `json:"total_balance"`
			GrantedBalance  string `json:"granted_balance"`
			ToppedUpBalance string `json:"topped_up_balance"`
		} `json:"balance_infos"`
	}
	endpoint := originRoot(resolved.BaseURL) + "/user/balance"
	if err := m.getJSON(ctx, endpoint, resolved.APIKey, &payload); err != nil {
		return nil, "", fmt.Errorf("DeepSeek 余额查询失败: %w", err)
	}
	if len(payload.BalanceInfos) == 0 {
		note := "DeepSeek 未返回余额明细"
		if !payload.IsAvailable {
			note = "DeepSeek 账户当前不可用"
		}
		return nil, note, nil
	}
	parts := make([]string, 0, len(payload.BalanceInfos))
	var amount *float64
	var currency string
	for index, item := range payload.BalanceInfos {
		text := strings.TrimSpace(strings.TrimSpace(item.Currency) + " " + strings.TrimSpace(item.TotalBalance))
		if text != "" {
			parts = append(parts, text)
		}
		if index == 0 {
			currency = strings.TrimSpace(item.Currency)
			if parsed, ok := parseFloatString(item.TotalBalance); ok {
				amount = floatPtr(parsed)
			}
		}
	}
	note := ""
	if !payload.IsAvailable {
		note = "DeepSeek 账户当前不可用（is_available=false）"
	}
	display := strings.Join(parts, " / ")
	if display == "" {
		display = "余额未知"
	}
	return &BalanceInfo{
		Display: display, Amount: amount, Currency: currency, UpdatedAt: m.now().UTC().Format(time.RFC3339),
	}, note, nil
}

// probeOpenRouter 调用 GET {base}/key（OpenRouter API key 额度接口）。
func (m *Manager) probeOpenRouter(ctx context.Context, resolved Resolved) (*BalanceInfo, string, error) {
	base := strings.TrimRight(strings.TrimSpace(resolved.BaseURL), "/")
	if strings.HasSuffix(base, "/api") {
		base += "/v1"
	}
	if !strings.HasSuffix(base, "/v1") && !strings.Contains(base, "/v1/") {
		base = originRoot(base) + "/api/v1"
	}
	endpoint := base + "/key"
	var payload struct {
		Data *struct {
			Label          string   `json:"label"`
			Limit          *float64 `json:"limit"`
			LimitRemaining *float64 `json:"limit_remaining"`
			Usage          float64  `json:"usage"`
			LimitReset     string   `json:"limit_reset"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := m.getJSON(ctx, endpoint, resolved.APIKey, &payload); err != nil {
		return nil, "", fmt.Errorf("OpenRouter 余额查询失败: %w", err)
	}
	if payload.Error != nil && payload.Error.Message != "" {
		return nil, "", fmt.Errorf("OpenRouter 余额查询失败: %s", payload.Error.Message)
	}
	if payload.Data == nil {
		return nil, "OpenRouter 未返回额度信息", nil
	}
	data := payload.Data
	notes := []string{fmt.Sprintf("已用 $%.2f", data.Usage)}
	if data.LimitReset != "" {
		notes = append(notes, "额度周期："+data.LimitReset)
	}
	info := &BalanceInfo{Currency: "USD", UpdatedAt: m.now().UTC().Format(time.RFC3339)}
	if data.LimitRemaining != nil {
		info.Amount = floatPtr(*data.LimitRemaining)
		info.Display = fmt.Sprintf("$%.2f 可用", *data.LimitRemaining)
	} else if data.Limit != nil && *data.Limit > 0 {
		remaining := *data.Limit - data.Usage
		if remaining < 0 {
			remaining = 0
		}
		info.Amount = floatPtr(remaining)
		info.Display = fmt.Sprintf("$%.2f 可用", remaining)
	} else {
		info.Display = "按量计费（无额度上限）"
	}
	return info, strings.Join(notes, " · "), nil
}

// probeGenericRelay 尝试 one-api / new-api 兼容中转的余额接口：
//
//	GET /v1/dashboard/billing/subscription -> { hard_limit_usd }
//	GET /v1/dashboard/billing/usage?start_date=&end_date= -> { total_usage }（单位：美分）
func (m *Manager) probeGenericRelay(ctx context.Context, resolved Resolved) (*BalanceInfo, string, error) {
	origin := originRoot(resolved.BaseURL)
	var subscription struct {
		HardLimitUSD       *float64 `json:"hard_limit_usd"`
		SystemHardLimitUSD *float64 `json:"system_hard_limit_usd"`
	}
	if err := m.getJSON(ctx, origin+"/v1/dashboard/billing/subscription", resolved.APIKey, &subscription); err != nil {
		return nil, "", fmt.Errorf("该提供商未提供可识别的余额查询接口（%v）", err)
	}
	limit := 0.0
	found := false
	if subscription.HardLimitUSD != nil {
		limit, found = *subscription.HardLimitUSD, true
	} else if subscription.SystemHardLimitUSD != nil {
		limit, found = *subscription.SystemHardLimitUSD, true
	}
	if !found {
		return nil, "", fmt.Errorf("该提供商余额接口响应缺少 hard_limit_usd")
	}
	now := m.now()
	startDate := now.AddDate(0, 0, -99).Format("2006-01-02")
	endDate := now.AddDate(0, 0, 1).Format("2006-01-02")
	usageURL := fmt.Sprintf("%s/v1/dashboard/billing/usage?start_date=%s&end_date=%s", origin, url.QueryEscape(startDate), url.QueryEscape(endDate))
	var usagePayload struct {
		TotalUsage float64 `json:"total_usage"`
	}
	used := 0.0
	note := ""
	if err := m.getJSON(ctx, usageURL, resolved.APIKey, &usagePayload); err != nil {
		note = "已获取额度上限，但用量查询失败: " + err.Error()
	} else {
		used = usagePayload.TotalUsage / 100.0
		note = fmt.Sprintf("已用 $%.2f / 额度 $%.2f", used, limit)
	}
	remaining := limit - used
	if remaining < 0 {
		remaining = 0
	}
	return &BalanceInfo{
		Display: fmt.Sprintf("$%.2f 可用", remaining), Amount: floatPtr(remaining), Currency: "USD",
		UpdatedAt: m.now().UTC().Format(time.RFC3339),
	}, note, nil
}
