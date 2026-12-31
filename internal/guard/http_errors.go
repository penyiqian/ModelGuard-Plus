package guard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// AdminHTTPError carries only safe diagnostics, never request headers or URLs.
type AdminHTTPError struct {
	StatusCode int
	RetryAfter time.Duration
	Message    string
}

func (e *AdminHTTPError) Error() string { return e.Message }

type UpstreamHTTPError struct {
	StatusCode int
	RetryAfter time.Duration
	Code, Type string
	quota      quotaLimit
}

func (e *UpstreamHTTPError) Error() string {
	if e.StatusCode == http.StatusOK && e.quota.window != "" {
		return e.quota.label()
	}
	s := fmt.Sprintf("上游 HTTP %d", e.StatusCode)
	if e.Code != "" {
		s += " · " + e.Code
	}
	if e.Type != "" && e.Type != e.Code {
		s += " · " + e.Type
	}
	return s
}

// ParseRetryAfter supports both delta-seconds and an HTTP date. Overflow and
// negative values are ignored; callers must not retry before a positive value.
func ParseRetryAfter(raw string, now time.Time) time.Duration {
	return retryAfter(raw, now, 24*time.Hour)
}

func retryAfter(raw string, now time.Time, limit time.Duration) time.Duration {
	raw = strings.TrimSpace(raw)
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n <= 0 {
			return 0
		}
		return time.Duration(min(n, int64(limit/time.Second))) * time.Second
	}
	if at, err := http.ParseTime(raw); err == nil && at.After(now) {
		return min(at.Sub(now), limit)
	}
	return 0
}

func safeErrorToken(raw string) string {
	// Whitelist protocol identifiers, not merely their characters: providers can
	// echo an arbitrary API key into error.code/type. Unknown values stay private.
	switch strings.ToLower(raw) {
	case "invalid_api_key", "invalid_authentication", "authentication_error",
		"permission_denied", "insufficient_permissions", "invalid_request_error",
		"invalid_request", "model_not_found", "model_not_supported", "unsupported_model",
		"unsupported_value", "unsupported_parameter", "missing_required_parameter",
		"invalid_value", "invalid_parameter", "invalid_parameter_error",
		"context_length_exceeded", "rate_limit_exceeded", "rate_limit_error",
		"usage_limit_reached", "insufficient_quota", "quota_exceeded", "billing_hard_limit_reached",
		"billing_not_active", "account_deactivated", "access_terminated",
		"organization_deactivated", "server_error", "internal_server_error",
		"overloaded_error", "temporarily_unavailable", "service_unavailable",
		"timeout", "request_timeout", "not_found_error", "bad_request_error",
		"forbidden", "not_found", "unprocessable_entity", "invalid_json":
		return strings.ToLower(raw)
	default:
		return ""
	}
}

type upstreamProblem struct {
	Code     string `json:"code"`
	Type     string `json:"type"`
	ResetsAt any    `json:"resets_at"`
	ResetsIn any    `json:"resets_in_seconds"`
}

func (problem upstreamProblem) failure(status int, headers http.Header) *UpstreamHTTPError {
	now := time.Now().UTC()
	e := &UpstreamHTTPError{StatusCode: status, RetryAfter: retryAfter(headers.Get("Retry-After"), now, 8*24*time.Hour), Code: safeErrorToken(problem.Code), Type: safeErrorToken(problem.Type)}
	if status == 429 || status == http.StatusOK {
		e.quota = headerQuota(headers, now)
	}
	for _, code := range []string{e.Code, e.Type} {
		switch code {
		case "usage_limit_reached", "insufficient_quota", "quota_exceeded", "billing_hard_limit_reached":
			if e.quota.window == "" {
				e.quota.window = "quota"
			}
		}
	}
	if status == 402 && e.quota.window == "" {
		e.quota.window = "quota"
	}
	if status == 429 || e.quota.window != "" {
		reset := quotaTime(problem.ResetsAt)
		if !reset.After(now) || reset.Sub(now) > 8*24*time.Hour {
			reset = resetAfter(now, problem.ResetsIn)
		}
		if reset.After(now) {
			e.RetryAfter = max(e.RetryAfter, reset.Sub(now))
		}
		if e.quota.window != "" && e.RetryAfter > 0 && now.Add(e.RetryAfter).After(e.quota.reset) {
			e.quota.reset = now.Add(e.RetryAfter)
		}
	}
	return e
}

func upstreamResponseError(res *http.Response) error {
	var body struct {
		Error upstreamProblem `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&body)
	e := body.Error.failure(res.StatusCode, res.Header)
	if e.quota.window != "" {
		return e
	}
	code := e.StatusCode
	if code >= 300 && code < 500 && code != 408 && code != 409 && code != 425 && code != 429 {
		return &ProbeConfigurationError{Message: e.Error(), StatusCode: code}
	}
	return e
}
func probeRetryDelay(err error, attempt int) (time.Duration, bool) {
	var permanent *ProbeConfigurationError
	if errors.As(err, &permanent) {
		return 0, false
	}
	base := 5 * time.Second
	if attempt >= 3 {
		base = 15 * time.Second
	}
	delay := time.Duration(float64(base) * (.8 + rand.Float64()*.4))
	var status *UpstreamHTTPError
	if errors.As(err, &status) && status.RetryAfter > delay {
		delay = status.RetryAfter
	}
	return delay, delay <= 60*time.Second
}

// AdminConnectionError preserves retry classification without exposing URLs or credentials.
type AdminConnectionError struct{ Cause error }

func (e *AdminConnectionError) Error() string { return "Sub2API 管理接口连接失败" }
func (e *AdminConnectionError) Unwrap() error { return e.Cause }
