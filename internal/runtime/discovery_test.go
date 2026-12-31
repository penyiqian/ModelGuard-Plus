package runtime

import (
	"context"
	"encoding/json"
	"github.com/cyeinfpro/ModelGuard/internal/guard"
	v1 "github.com/cyeinfpro/ModelGuard/internal/pluginv1"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscoveryWithMonitoringDisabledAndPassiveHealth(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Write([]byte(`{"code":0,"data":{"items":[{"id":7,"name":"Real account","platform":"openai","type":"oauth","status":"active","schedulable":true}],"total":1,"page":1,"pages":1}}`))
	}))
	defer s.Close()
	api, _ := grpcFixture(t)
	cfg, _ := json.Marshal(map[string]any{"admin_url": s.URL, "admin_key": "key", "enabled": false})
	applied, err := api.ApplyConfig(context.Background(), &v1.ApplyConfigRequest{ConfigJson: cfg})
	if err != nil || !applied.Applied {
		t.Fatal(err)
	}
	var snapshot map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h, _ := api.Health(context.Background(), &v1.HealthRequest{})
		json.Unmarshal([]byte(h.StatusJson), &snapshot)
		if len(snapshot["accounts"].([]any)) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(snapshot["accounts"].([]any)) != 1 || snapshot["target_count"] != float64(0) || snapshot["monitoring_state"] != "disabled" {
		t.Fatal(snapshot)
	}
	before := requests.Load()
	for i := 0; i < 4; i++ {
		api.Health(context.Background(), &v1.HealthRequest{})
	}
	if requests.Load() != before {
		t.Fatal("Health performed network I/O")
	}
	result, err := api.TestConfig(context.Background(), &v1.TestConfigRequest{ConfigJson: cfg})
	if err != nil || !result.Success || requests.Load() <= before {
		t.Fatal("empty targets bypassed real credential check")
	}
}
func TestDiagnosticRejectsInvalidKeyWithoutTargets(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer s.Close()
	api, _ := grpcFixture(t)
	cfg, _ := json.Marshal(map[string]any{"admin_url": s.URL, "admin_key": "invalid"})
	r, err := api.TestConfig(context.Background(), &v1.TestConfigRequest{ConfigJson: cfg})
	if err != nil || r.Success {
		t.Fatal("invalid key falsely passed")
	}
}

func TestHealthCountsOnlyTargetsInLastSuccessfulDiscovery(t *testing.T) {
	p, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p.config.Targets = []guard.Target{{AccountID: 1, Enabled: true}, {AccountID: 2, Enabled: true}}
	check := func(want int) {
		t.Helper()
		h, err := p.Health(context.Background(), &v1.HealthRequest{})
		if err != nil {
			t.Fatal(err)
		}
		var status healthStatus
		if err := json.Unmarshal([]byte(h.StatusJson), &status); err != nil {
			t.Fatal(err)
		}
		if status.TargetCount != want || len(status.ConfiguredTargets) != 2 {
			t.Fatalf("count %d, want %d, configured %d", status.TargetCount, want, len(status.ConfiguredTargets))
		}
	}
	p.accountsUpdated = time.Now()
	p.cacheAccountsLocked([]guard.AccountOption{{ID: 1}})
	check(1)
	p.accountsError = "timeout"
	check(1)
	p.accountsError = ""
	p.cacheAccountsLocked(nil)
	check(0)
}

func TestLocalSaveDoesNotRefreshDirectory(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Write([]byte(`{"code":0,"data":{"items":[],"total":0,"page":1}}`))
	}))
	defer server.Close()
	api, p := grpcFixture(t)
	defer p.Close()
	c := guard.DefaultConfig()
	c.DataDir = t.TempDir()
	c.AdminURL = server.URL
	c.AdminKey = "mock"
	c.Policy.DisableUpdates = true
	target := guard.Target{AccountID: 1, Enabled: true, Model: "gpt-6.1-terra", Expected: "gpt-6.1-terra"}
	apply := func() {
		t.Helper()
		raw, _ := json.Marshal(c)
		res, err := api.ApplyConfig(t.Context(), &v1.ApplyConfigRequest{ConfigJson: raw})
		if err != nil || !res.Applied {
			t.Fatal(res, err)
		}
	}
	apply()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.RLock()
		loaded := !p.accountsUpdated.IsZero()
		p.mu.RUnlock()
		if loaded {
			break
		}
		time.Sleep(time.Millisecond)
	}
	first := time.Now()
	c.Targets = []guard.Target{target}
	apply()
	var snapshot struct{ State guard.State }
	if err := json.Unmarshal([]byte(p.engine.Snapshot()), &snapshot); err != nil {
		t.Fatal(err)
	}
	if r := snapshot.State.Records[1]; r == nil || r.NextAt.Before(first.Add(time.Duration(c.NormalSeconds)*time.Second)) {
		t.Fatal("first selection was not scheduled", r)
	}
	p.mu.RLock()
	epoch := p.accountsEpoch
	p.mu.RUnlock()
	target.AccountID = 2
	c.Targets = append(c.Targets, target)
	apply()
	c.Targets = c.Targets[:1]
	apply()
	c.AutoPause = true
	apply()
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.accountsEpoch != epoch || p.discoveryRefresh || requests.Load() != 1 {
		t.Fatal("local save restarted discovery", requests.Load())
	}
}
