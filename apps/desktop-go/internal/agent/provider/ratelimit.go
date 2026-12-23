package provider

import (
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// RateLimitWindow 与 Codex 的 RateLimitWindow 对齐（参考 codex-rs/protocol/src/protocol.rs）。
type RateLimitWindow struct {
	UsedPercent     float64 `json:"usedPercent,omitempty"`
	WindowMinutes   int64   `json:"windowMinutes,omitempty"`
	ResetsAt        int64   `json:"resetsAt,omitempty"` // Unix 秒
	ResetsInSeconds int64   `json:"resetsInSeconds,omitempty"`
}

// RateLimits 是从模型响应头解析出的用量/订阅窗口快照。
// IsSubscription 表示响应来自订阅式账号（x-codex-* 头或 plan type）。
type RateLimits struct {
	IsSubscription   bool             `json:"isSubscription,omitempty"`
	PlanType         string           `json:"planType,omitempty"`
	Primary          *RateLimitWindow `json:"primary,omitempty"`
	Secondary        *RateLimitWindow `json:"secondary,omitempty"`
	CreditsBalance   string           `json:"creditsBalance,omitempty"`
	CreditsUnlimited bool             `json:"creditsUnlimited,omitempty"`
}

func headerValue(h http.Header, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(h.Get(key)); value != "" {
			return value
		}
	}
	return ""
}

func parseFloatHeader(h http.Header, keys ...string) (float64, bool) {
	raw := headerValue(h, keys...)
	if raw == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

func parseIntHeader(h http.Header, keys ...string) (int64, bool) {
	value, ok := parseFloatHeader(h, keys...)
	if !ok {
		return 0, false
	}
	return int64(value), true
}

func parseBoolHeader(h http.Header, keys ...string) (bool, bool) {
	raw := strings.ToLower(headerValue(h, keys...))
	switch raw {
	case "true", "1", "yes":
		return true, true
	case "false", "0", "no":
		return false, true
	}
	return false, false
}

// parseResetValue 解析重置时间：Unix 秒/毫秒、RFC3339、Go duration（如 6m0s）或秒数。
func parseResetValue(raw string, now time.Time) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if number, err := strconv.ParseFloat(raw, 64); err == nil {
		if number > 1e12 { // 毫秒
			return int64(number / 1000), true
		}
		if number > 1e9 { // Unix 秒
			return int64(number), true
		}
		// 纯数字且较小：按相对秒数处理（仅 resets-in-seconds 使用；调用方区分）
		return 0, false
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.Unix(), true
	}
	if duration, err := time.ParseDuration(raw); err == nil {
		return now.Add(duration).Unix(), true
	}
	return 0, false
}

func parseWindow(h http.Header, prefix string, now time.Time, requireCodex bool) (window *RateLimitWindow, sawCodex bool) {
	used, hasUsed := parseFloatHeader(h, "x-codex-"+prefix+"-used-percent")
	windowMinutes, hasMinutes := parseIntHeader(h, "x-codex-"+prefix+"-window-minutes")
	resetsAt := int64(0)
	hasReset := false
	if raw := headerValue(h, "x-codex-"+prefix+"-resets-at"); raw != "" {
		if parsed, ok := parseResetValue(raw, now); ok {
			resetsAt, hasReset = parsed, true
		}
	}
	if !hasReset {
		if seconds, ok := parseFloatHeader(h, "x-codex-"+prefix+"-resets-in-seconds"); ok && seconds > 0 {
			resetsAt = now.Unix() + int64(seconds)
			hasReset = true
		}
	}
	if !hasUsed && !hasMinutes && !hasReset {
		return nil, false
	}
	_ = requireCodex
	window = &RateLimitWindow{UsedPercent: used, WindowMinutes: windowMinutes, ResetsAt: resetsAt}
	if hasUsed || hasMinutes || hasReset {
		sawCodex = true
	}
	if hasReset {
		window.ResetsInSeconds = resetsAt - now.Unix()
		if window.ResetsInSeconds < 0 {
			window.ResetsInSeconds = 0
		}
	}
	return window, sawCodex
}

// ParseRateLimits 解析 Codex 风格的订阅/限额头（参考 codex-rs/protocol RateLimitSnapshot）。
// 也兼容部分网关返回的 x-codex-plan-type / credits 字段；没有相关头时返回 nil。
func ParseRateLimits(h http.Header, now time.Time) *RateLimits {
	if h == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	primary, sawPrimary := parseWindow(h, "primary", now, true)
	secondary, sawSecondary := parseWindow(h, "secondary", now, true)
	planType := headerValue(h, "x-codex-plan-type", "x-plan-type")
	credits := headerValue(h, "x-codex-credits-balance")
	creditsUnlimited, _ := parseBoolHeader(h, "x-codex-credits-unlimited")
	if primary == nil && secondary == nil && planType == "" && credits == "" && !creditsUnlimited {
		return nil
	}
	return &RateLimits{
		IsSubscription: sawPrimary || sawSecondary || planType != "" || headerValue(h, "x-codex-credits-has-credits") != "",
		PlanType:       planType, Primary: primary, Secondary: secondary,
		CreditsBalance: credits, CreditsUnlimited: creditsUnlimited,
	}
}

// NextResetAt 返回最近一次未来的窗口重置时间（优先 primary/secondary 较早者）。
func (r *RateLimits) NextResetAt(now time.Time) (int64, bool) {
	if r == nil {
		return 0, false
	}
	var best int64
	for _, window := range []*RateLimitWindow{r.Primary, r.Secondary} {
		if window == nil || window.ResetsAt <= 0 {
			continue
		}
		if window.ResetsAt < now.Unix()-60 {
			continue
		}
		if best == 0 || window.ResetsAt < best {
			best = window.ResetsAt
		}
	}
	if best == 0 {
		return 0, false
	}
	return best, true
}

var (
	quotaResetTimeRe    = regexp.MustCompile(`(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2}:\d{2})`)
	quotaResetRFC3339Re = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})`)
	quotaResetWordRe    = regexp.MustCompile(`(?i)重置|reset|刷新`)
)

// IsPlausibleQuotaResetAt 判断重置时刻是否可信（过去 1 天 ~ 未来 35 天）。
func IsPlausibleQuotaResetAt(at, now time.Time) bool {
	if at.IsZero() {
		return false
	}
	return !at.Before(now.Add(-24*time.Hour)) && !at.After(now.Add(35*24*time.Hour))
}

// ParseQuotaResetAt 从额度错误原文读取重置时刻（借 ZCode parseQuotaResetAt：仅当文本提到重置/reset，
// 支持 RFC3339 或 "YYYY-MM-DD HH:MM:SS"（按 +08:00 解释））。
func ParseQuotaResetAt(message string, now time.Time) (time.Time, bool) {
	if now.IsZero() {
		now = time.Now()
	}
	if !quotaResetWordRe.MatchString(message) {
		return time.Time{}, false
	}
	if match := quotaResetRFC3339Re.FindString(message); match != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, match); err == nil && IsPlausibleQuotaResetAt(parsed, now) {
			return parsed, true
		}
	}
	if match := quotaResetTimeRe.FindStringSubmatch(message); len(match) == 3 {
		parsed, err := time.Parse(time.RFC3339, match[1]+"T"+match[2]+"+08:00")
		if err == nil && IsPlausibleQuotaResetAt(parsed, now) {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// ParseRetryAfter 解析 Retry-After（秒数或 HTTP 日期），返回未来时刻。
func ParseRetryAfter(value string, now time.Time) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		if seconds <= 0 {
			return time.Time{}, false
		}
		at := now.Add(time.Duration(seconds * float64(time.Second)))
		return at, IsPlausibleQuotaResetAt(at, now)
	}
	if parsed, err := http.ParseTime(value); err == nil && IsPlausibleQuotaResetAt(parsed, now) {
		return parsed, true
	}
	return time.Time{}, false
}
