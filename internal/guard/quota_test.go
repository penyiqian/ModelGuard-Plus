package guard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cyeinfpro/ModelGuard/internal/fingerprint"
)

func TestQuotaHostPreflightAndRestart(t *testing.T) {
	e, admin, verdict, calls := fixture(t)
	*verdict = "match"
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(3 * time.Hour)
	admin.account.Extra = map[string]any{"codex_5h_used_percent": 100., "codex_5h_reset_at": reset.Format(time.RFC3339)}
	if err := e.Tick(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	r := e.Store.State.Records[1]
	due := reset.Add(5 * time.Minute)
	if *calls != 0 || e.Store.State.Requests != 0 || r.Hold || r.QuotaWindow != "5h" || !r.NextAt.Equal(due) || e.Store.State.Spending.SavedRequests != 3 {
		t.Fatalf("unexpected preflight: %+v", r)
	}
	c := e.CurrentConfig()
	c.RetrySeconds = 300
	c.Targets[0].Model = "gpt-6.3-astra"
	if err := e.UpdateConfig(c); err != nil {
		t.Fatal(err)
	}
	e.Store.Close()
	restarted, err := NewEngine(c, e.Detector, admin, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Store.Close()
	restarted.Evaluate = e.Evaluate
	if err := restarted.Tick(t.Context(), due.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if *calls != 0 || admin.reads != 1 || !restarted.Store.State.Records[1].NextAt.Equal(due) {
		t.Fatal("settings/restart reset cooldown")
	}
	if err := restarted.RequestManual("bulk"); err != nil {
		t.Fatal(err)
	}
	restarted.runManual(t.Context(), <-restarted.manualQueue)
	if *calls != 0 || restarted.Store.State.Manual.Skipped != 1 || restarted.Store.State.Spending.SavedRequests != 6 {
		t.Fatalf("bulk during cooldown: calls=%d run=%+v spending=%+v", *calls, restarted.Store.State.Manual, restarted.Store.State.Spending)
	}
	if err := restarted.Tick(t.Context(), due); err != nil {
		t.Fatal(err)
	}
	if *calls != 1 || restarted.Store.State.Records[1].QuotaWindow != "" {
		t.Fatal("expired snapshot prevented the next check")
	}
}

func TestQuotaWindowsAndStaleHostUsage(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	a := Account{Extra: map[string]any{"codex_5h_used_percent": "100", "codex_usage_updated_at": now.Format(time.RFC3339), "codex_5h_reset_after_seconds": 3600., "codex_7d_used_percent": 100, "codex_7d_reset_at": float64(now.Add(72 * time.Hour).UnixMilli())}}
	r := &Record{}
	if q := a.quota(now, r, Policy{}); q.window != "7d" || q.reset.Sub(now) != 72*time.Hour {
		t.Fatalf("wrong later window: %+v", q)
	}
	delete(a.Extra, "codex_7d_used_percent")
	if q := a.quota(now.Add(time.Minute), r, Policy{}); q.window != "5h" || q.reset.Sub(now) != time.Hour {
		t.Fatalf("relative reset drifted: %+v", q)
	}
	a.Extra = map[string]any{"codex_5h_used_percent": 100}
	if q := a.quota(now, r, Policy{}); q.until(now, Policy{}).Sub(now) != 5*time.Hour {
		t.Fatal("missing fallback")
	}
	if q := a.quota(now.Add(5*time.Hour), r, Policy{}); q.window != "" {
		t.Fatal("stale usage created a perpetual lock")
	}
}

func TestQuotaNewMemberAndExplicitForce(t *testing.T) {
	e := parallelFixture(t, 2, 1)
	admin := e.Admin.(*parallelAdmin)
	first := admin.accounts[1]
	first.Extra = map[string]any{"codex_5h_used_percent": 100}
	admin.accounts[1] = first
	var checked []int64
	e.Evaluate = func(_ context.Context, a Account, _ Target) (*fingerprint.Analysis, string, error) {
		checked = append(checked, a.ID)
		return &fingerprint.Analysis{Decision: "match", Used: 3}, "match", nil
	}
	targets := e.ManagedTargets()
	if err := e.UpdateManagedTargets(targets[:1]); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.UpdateManagedTargets(nil); err != nil {
		t.Fatal(err)
	}
	if err := e.UpdateManagedTargets(targets); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(checked) != "[2]" || e.Store.State.Records[1].Status != StatusSkipped {
		t.Fatalf("new member check: %v", checked)
	}
	if err := e.QueueChecks("invalid", []int64{1, 2}, true); err == nil {
		t.Fatal("bulk force accepted")
	}
	if err := e.QueueChecks("force", []int64{1}, true); err != nil {
		t.Fatal(err)
	}
	e.runManual(t.Context(), <-e.manualQueue)
	if fmt.Sprint(checked) != "[2 1]" || e.Store.State.Manual.Passed != 1 || !e.Store.State.Records[1].CooldownUntil.IsZero() {
		t.Fatalf("force result: %v %+v", checked, e.Store.State.Manual)
	}
}

func TestQuotaResponses(t *testing.T) {
	reset := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		headers http.Header
		window  string
		delay   time.Duration
	}{
		{"absolute reset", 429, fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d}}`, reset.Unix()), nil, "quota", 0},
		{"no reset", 429, `{"error":{"code":"insufficient_quota","message":"PRIVATE"}}`, nil, "quota", 5 * time.Hour},
		{"weekly retry after", 429, `{"error":{"code":"quota_exceeded"}}`, http.Header{"Retry-After": {"259200"}}, "quota", 72*time.Hour + 5*time.Minute},
		{"SSE", 200, `data: {"type":"response.failed","response":{"error":{"code":"usage_limit_reached","message":"PRIVATE","resets_in_seconds":1800}}}`, nil, "quota", 35 * time.Minute},
		{"SSE string", 200, `data: {"type":"error","error":"PRIVATE","code":"quota_exceeded"}`, nil, "quota", 5 * time.Hour},
		{"window headers", 200, "", http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Window-Minutes": {"300"}, "X-Codex-Primary-Reset-After-Seconds": {"3600"}}, "5h", 65 * time.Minute},
		{"plain 429", 429, `{"error":{"code":"rate_limit_exceeded"}}`, nil, "rate", 15 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, admin, _, _ := fixture(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for key, values := range tc.headers {
					w.Header()[key] = values
				}
				w.WriteHeader(tc.status)
				fmt.Fprintln(w, tc.body)
			}))
			defer server.Close()
			admin.account.Type = "apikey"
			admin.account.Credentials = map[string]any{"base_url": server.URL, "api_key": "PRIVATE"}
			e.Evaluate = nil
			e.Probe = &Prober{}
			if err := e.Tick(t.Context(), time.Now()); err != nil {
				t.Fatal(err)
			}
			r := e.Store.State.Records[1]
			due := r.CheckedAt.Add(tc.delay)
			if tc.delay == 0 {
				due = reset.Add(5 * time.Minute)
			}
			if r.NextAt.Sub(due).Abs() > time.Second || !r.NextAt.Equal(r.CooldownUntil) || r.QuotaWindow != tc.window {
				t.Fatalf("want %v, got %+v", due, r)
			}
			if err := e.Tick(t.Context(), time.Now().Add(3*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if e.Store.State.Requests != 1 || admin.pauses != 0 || strings.Contains(e.Snapshot(), "PRIVATE") {
				t.Fatalf("unexpected sampling or disclosure: %d requests", e.Store.State.Requests)
			}
			if tc.window != "rate" && e.Store.State.Spending.SavedRequests != 2 {
				t.Fatal("wrong remaining request count")
			}
		})
	}
}

func TestQuotaAuthBlockUntilAccountUpdate(t *testing.T) {
	e, admin, _, _ := fixture(t)
	e.Evaluate = nil
	e.Probe = probeFunc(func(context.Context, Account, Target, string) (string, error) {
		return "", upstreamResponseError(&http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader(""))})
	})
	var auth *ProbeConfigurationError
	if err := e.Tick(t.Context(), time.Now()); !errors.As(err, &auth) {
		t.Fatalf("expected auth failure: %v", err)
	}
	r := e.Store.State.Records[1]
	if err := e.Tick(t.Context(), r.NextAt); err != nil {
		t.Fatal(err)
	}
	if !r.AuthBlocked || e.Store.State.Requests != 1 {
		t.Fatal("sent another request with the same auth version")
	}
	admin.account.UpdatedAt = "new"
	if err := e.Tick(t.Context(), r.NextAt); !errors.As(err, &auth) || e.Store.State.Requests != 2 {
		t.Fatal("account update did not recheck")
	}
}

func TestQuotaBackoffSteps(t *testing.T) {
	for category, steps := range map[string][]int{"上游限流": {15, 30, 60, 60}, "请求超时": {2, 5, 15, 15}, "上游异常": {5, 15, 30, 30}} {
		r := Record{Category: category, CheckedAt: time.Now()}
		for _, minutes := range steps {
			r.NextAt = r.CheckedAt
			r.backoff(category, Policy{})
			if r.CooldownUntil.Sub(r.CheckedAt) != time.Duration(minutes)*time.Minute {
				t.Fatalf("%s: expected %d minutes: %+v", category, minutes, r)
			}
		}
	}
}
