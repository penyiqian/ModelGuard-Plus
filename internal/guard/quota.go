package guard

import (
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Only normalized window names and timestamps enter the monitor state.
type quotaLimit struct {
	window   string
	reset    time.Time
	fallback bool
}

func (q *quotaLimit) include(window string, reset time.Time) {
	if q.window == "" || reset.After(q.reset) {
		q.window, q.reset, q.fallback = window, reset, false
	}
}

func (q quotaLimit) label() string {
	switch q.window {
	case "5h":
		return "5 小时额度耗尽"
	case "7d":
		return "周额度耗尽"
	case "rate":
		return "上游限流"
	default:
		return "额度不足"
	}
}

func (q quotaLimit) until(now time.Time, p Policy) time.Time {
	if q.fallback {
		return q.reset
	}
	if q.reset.After(now) && (!p.IgnoreQuotaReset || q.window == "rate") {
		return q.reset.Add(time.Duration(orDefault(p.BufferMinutes, 5)) * time.Minute)
	}
	return now.Add(time.Duration(orDefault(p.FallbackHours, 5)) * time.Hour)
}

func orDefault(value, fallback int) int {
	if value == 0 {
		return fallback
	}
	return value
}

func quotaTime(raw any) time.Time {
	value := fmt.Sprint(raw)
	if number, ok := raw.(float64); ok {
		value = strconv.FormatFloat(number, 'f', -1, 64)
	}
	if stamp, err := strconv.ParseInt(value, 10, 64); err == nil && stamp > 0 {
		switch {
		case stamp < 1e11:
			return time.Unix(stamp, 0).UTC()
		case stamp < 1e14:
			return time.UnixMilli(stamp).UTC()
		}
	}
	at, _ := time.Parse(time.RFC3339, value)
	return at.UTC()
}

func resetAfter(base time.Time, raw any) time.Time {
	seconds, err := strconv.ParseInt(fmt.Sprint(raw), 10, 64)
	if err != nil || base.IsZero() || seconds <= 0 || seconds > 8*86400 {
		return time.Time{}
	}
	return base.Add(time.Duration(seconds) * time.Second)
}

func exhausted(raw any) bool {
	percent, err := strconv.ParseFloat(fmt.Sprint(raw), 64)
	return err == nil && percent >= 100 && percent <= 1000
}

func (a Account) quota(now time.Time, r *Record, p Policy) quotaLimit {
	unknownReset := false
	var q quotaLimit
	updated := quotaTime(a.Extra["codex_usage_updated_at"])
	for _, window := range []string{"5h", "7d"} {
		key := "codex_" + window + "_"
		if !exhausted(a.Extra[key+"used_percent"]) {
			continue
		}
		at := quotaTime(a.Extra[key+"reset_at"])
		if at.IsZero() {
			// Relative resets belong to the original usage snapshot, not each poll.
			at = resetAfter(updated, a.Extra[key+"reset_after_seconds"])
		}
		if at.IsZero() {
			// Anchor missing reset data once. A stale 100% reading must not
			// postpone the next real check on every discovery or restart.
			unknownReset = true
			if r.QuotaObservedAt.IsZero() {
				r.QuotaObservedAt = now
			}
			anchor := updated
			if anchor.IsZero() || anchor.After(now) {
				anchor = r.QuotaObservedAt
			}
			due := anchor.Add(time.Duration(orDefault(p.FallbackHours, 5)) * time.Hour)
			if due.After(now) && due.After(q.reset) {
				q = quotaLimit{window: window, reset: due, fallback: true}
			}
			continue
		}
		if at.After(now) && at.Sub(now) <= 8*24*time.Hour {
			q.include(window, at)
		}
	}
	if !unknownReset {
		r.QuotaObservedAt = time.Time{}
	}
	if at := a.RateLimitResetAt; at != nil && at.After(now) && at.Sub(now) <= 8*24*time.Hour {
		if q.window == "" {
			q.window = "rate"
		}
		if at.After(q.reset) {
			q.reset, q.fallback = at.UTC(), false
		}
	}
	return q
}

func headerQuota(h http.Header, now time.Time) quotaLimit {
	var q quotaLimit
	for _, prefix := range []string{"X-Codex-Primary-", "X-Codex-Secondary-"} {
		if !exhausted(h.Get(prefix + "Used-Percent")) {
			continue
		}
		window := "quota"
		switch h.Get(prefix + "Window-Minutes") {
		case "300":
			window = "5h"
		case "10080":
			window = "7d"
		}
		q.include(window, resetAfter(now, h.Get(prefix+"Reset-After-Seconds")))
	}
	return q
}

func (e *Engine) skipQuota(r *Record, q quotaLimit, now time.Time, skipped int) error {
	until := q.until(now, e.Config.Policy)
	if r.CooldownUntil.After(until) && r.QuotaWindow != "" && r.QuotaWindow != "rate" {
		q.window, until = r.QuotaWindow, r.CooldownUntil
	}
	r.QuotaWindow, r.CooldownUntil = q.window, until
	r.NextAt = r.CooldownUntil
	r.Status, r.Category, r.Reason = StatusSkipped, q.label(), q.label()+"，等待额度窗口重置"
	r.RecoveryAt = time.Time{}
	r.Analysis, r.RecoveryPasses, r.Streak, r.RetryStep = nil, 0, 0, 0
	r.AuthBlocked, r.AuthVersion = false, ""
	e.Store.Event(r.AccountID, "cooldown", r.Reason, now)
	e.countSkip(now, skipped)
	return e.save()
}

func (e *Engine) countSkip(now time.Time, requests int) {
	spend := &e.Store.State.Spending
	spend.roll(now)
	spend.Skipped++
	spend.SavedRequests += requests
}

func (r *Record) backoff(previous string, policy Policy) {
	first := orDefault(policy.LimitMinutes, 15)
	var minutes [3]int
	switch r.Category {
	case "上游限流":
		minutes = [3]int{first, min(60, first*2), min(60, first*4)}
	case "上游异常":
		minutes = [3]int{5, 15, 30}
	case "请求超时", "网络异常":
		minutes = [3]int{2, 5, 15}
	default:
		r.RetryStep = 0
		return
	}
	if previous != r.Category {
		r.RetryStep = 0
	}
	r.RetryStep = min(2, max(0, r.RetryStep)) + 1
	due := r.CheckedAt.Add(time.Duration(minutes[r.RetryStep-1]) * time.Minute)
	if due.After(r.NextAt) {
		r.NextAt = due
	}
	r.CooldownUntil = r.NextAt
	if r.Category == "上游限流" {
		r.QuotaWindow = "rate"
	}
}
