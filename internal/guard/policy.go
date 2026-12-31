package guard

import (
	"errors"
	"strings"
	"time"
)

type Policy struct {
	DisableQuota     bool    `json:"disable_quota,omitempty"`
	IgnoreQuotaReset bool    `json:"ignore_quota_reset,omitempty"`
	BufferMinutes    int     `json:"buffer_minutes,omitempty"`
	FallbackHours    int     `json:"fallback_hours,omitempty"`
	LimitMinutes     int     `json:"limit_minutes,omitempty"`
	AllowBulkRetry   bool    `json:"allow_bulk_retry,omitempty"`
	DisableForce     bool    `json:"disable_force,omitempty"`
	ForgetCooldown   bool    `json:"forget_cooldown,omitempty"`
	Mode             string  `json:"mode,omitempty"`
	MinSeconds       int     `json:"min_seconds,omitempty"`
	MaxSeconds       int     `json:"max_seconds,omitempty"`
	AccountRequests  int     `json:"account_requests,omitempty"`
	DailyTokens      int64   `json:"daily_tokens,omitempty"`
	RequestPrice     float64 `json:"request_price,omitempty"`
	MonthlyLimit     float64 `json:"monthly_limit,omitempty"`
	DisableUpdates   bool    `json:"disable_updates,omitempty"`
}

func (p Policy) validate() error {
	if p.BufferMinutes < 0 || p.BufferMinutes > 60 || p.FallbackHours < 0 || p.FallbackHours > 168 || p.LimitMinutes < 0 || p.LimitMinutes > 60 {
		return errors.New("请检查额度重置缓冲时间、冷却时长和限流间隔")
	}
	if p.Mode != "" && p.Mode != "smart" && p.Mode != "saving" {
		return errors.New("未知巡检模式")
	}
	low, high := p.bounds()
	if low < 300 || high > 86400 || low > high {
		return errors.New("智能巡检间隔应在 300 到 86400 秒之间，且下限不能超过上限")
	}
	if p.AccountRequests < 0 || p.AccountRequests > 10000 || (p.AccountRequests > 0 && p.AccountRequests < 3) || p.DailyTokens < 0 || p.DailyTokens > 1e12 || p.RequestPrice < 0 || p.RequestPrice > 1e6 || p.MonthlyLimit < 0 || p.MonthlyLimit > 1e9 || (p.MonthlyLimit > 0 && p.RequestPrice == 0) {
		return errors.New("请检查请求、Token 和费用预算，启用月限额需要填写每次请求的估价")
	}
	return nil
}
func (p Policy) bounds() (int, int) {
	low, high := p.MinSeconds, p.MaxSeconds
	if low == 0 {
		low = 900
	}
	if high == 0 {
		high = 14400
	}
	return low, high
}
func normalInterval(c Config, streak int) int {
	if c.Policy.Mode == "" {
		return c.NormalSeconds
	}
	seconds := 900
	for _, threshold := range []int{3, 10, 20, 50} {
		if streak >= threshold {
			seconds *= 2
		}
	}
	if c.Policy.Mode == "saving" {
		seconds *= 2
	}
	low, high := c.Policy.bounds()
	return max(low, min(high, seconds))
}

func failureCategory(verdict, reason string) string {
	switch verdict {
	case "match", "family_match":
		return ""
	case "mismatch":
		return "指纹不符"
	case "indeterminate", "inconclusive":
		return "评分不确定"
	}
	reason = strings.ToLower(reason)
	for _, rule := range []struct {
		category string
		terms    []string
	}{
		{"预算不足", []string{"预算", "限额"}},
		{"额度不足", []string{"usage_limit_reached", "quota", "billing_", "http 402"}},
		{"账号受限", []string{"deactivated", "access_terminated", "过期"}},
		{"凭据失效", []string{"http 401", "invalid_api_key", "authentication", "凭据", "密钥"}},
		{"权限不足", []string{"http 403", "permission"}},
		{"模型不可用", []string{"model_not_", "unsupported_model"}},
		{"上游限流", []string{"http 429", "rate_limit"}},
		{"请求超时", []string{"超时", "deadline", "timeout", "http 408"}},
		{"上游异常", []string{"http 5", "server_error", "overload"}},
		{"拒绝回答", []string{"拒绝完成"}},
		{"样本无效", []string{"有效数字", "输出为空", "sse", "response."}},
		{"网络异常", []string{"连接", "网络", "代理", "请求失败"}},
		{"配置异常", []string{"配置", "不支持", "仅支持", "http 400"}},
	} {
		for _, term := range rule.terms {
			if strings.Contains(reason, term) {
				return rule.category
			}
		}
	}
	return "其他异常"
}

// Counts and estimates use UTC, the same boundary as the durable request lease.
type Spending struct {
	Skipped       int           `json:"skipped,omitempty"`
	SavedRequests int           `json:"saved_requests,omitempty"`
	Day           string        `json:"day"`
	Accounts      map[int64]int `json:"accounts,omitempty"`
	Tokens        int64         `json:"tokens"`
	Unknown       int           `json:"unknown"`
	MonthCost     float64       `json:"month_cost"`
	DayCost       float64       `json:"day_cost"`
}

func (s *Spending) roll(now time.Time) {
	day := now.UTC().Format(time.DateOnly)
	if day == s.Day {
		// Empty account maps are omitted when all rounds were skipped.
		if s.Accounts == nil {
			s.Accounts = map[int64]int{}
		}
		return
	}
	if !strings.HasPrefix(s.Day, day[:7]) {
		s.MonthCost = 0
	}
	s.Skipped, s.SavedRequests = 0, 0
	s.Day, s.Accounts, s.Tokens, s.Unknown, s.DayCost = day, map[int64]int{}, 0, 0, 0
}
func (s *Spending) check(p Policy, id int64, requests, reserved int, now time.Time) (string, time.Time) {
	s.roll(now)
	if p.AccountRequests > 0 && s.Accounts[id]+requests > p.AccountRequests {
		return "该账号今日请求预算不足", nextBudgetReset(now)
	}
	if p.DailyTokens > 0 && s.Tokens >= p.DailyTokens {
		return "今日已上报 Token 达到预算", nextBudgetReset(now)
	}
	if p.MonthlyLimit > 0 && s.MonthCost+float64(requests+reserved)*p.RequestPrice > p.MonthlyLimit+1e-9 {
		now = now.UTC()
		return "本月预估费用预算不足", time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	}
	return "", time.Time{}
}
