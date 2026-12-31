package guard

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cyeinfpro/ModelGuard/internal/fingerprint"
)

func TestMembershipAndManualScopes(t *testing.T) {
	e := parallelFixture(t, 3, 1)
	e.Config.AutoJoin = true
	targets := e.Config.Targets
	e.Config.Targets = nil
	var calls []int64
	e.Evaluate = func(_ context.Context, a Account, _ Target) (*fingerprint.Analysis, string, error) {
		calls = append(calls, a.ID)
		return &fingerprint.Analysis{Decision: "match", Used: 3, Predicted: "astra"}, "match", nil
	}
	syncAndCheck := func(n int, want ...int64) {
		t.Helper()
		calls = nil
		options := []AccountOption{}
		for _, target := range targets[:n] {
			options = append(options, AccountOption{ID: target.AccountID, Supported: true, Status: "active", Schedulable: true, SuggestedModel: target.Model, SuggestedExpected: target.Expected})
		}
		next, _, err := e.DiscoverTargets(e.Config, options)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.UpdateManagedTargets(next); err != nil {
			t.Fatal(err)
		}
		if err = e.Tick(context.Background(), time.Now()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(calls, want) {
			t.Fatalf("got %v want %v", calls, want)
		}
	}
	syncAndCheck(2, 1, 2)
	deadline := e.Store.State.Records[1].NextAt
	e.SetGroupSyncBlocked(true)
	syncAndCheck(3, 3)
	syncAndCheck(3)
	syncAndCheck(2)
	if !deadline.Equal(e.Store.State.Records[1].NextAt) {
		t.Fatal("changed unrelated deadline")
	}
	for _, bad := range [][]int64{{}, {3}, {1, 1}, {1, 99}} {
		if e.RequestAccounts("invalid", bad) == nil {
			t.Fatalf("invalid subset %v accepted", bad)
		}
	}
	if err := e.RequestAccounts("one", []int64{2}); err != nil {
		t.Fatal(err)
	}
	e.runManual(context.Background(), <-e.manualQueue)
	if !slices.Equal(calls, []int64{2}) || e.Store.State.Manual.Total != 1 {
		t.Fatal(calls)
	}
	var snapshot struct {
		Analytics map[string]window `json:"analytics"`
	}
	if err := json.Unmarshal([]byte(e.Snapshot()), &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"24", "168", "720"} {
		if snapshot.Analytics[key].Models["astra"] != 4 {
			t.Fatal(key, snapshot.Analytics)
		}
	}
}

func TestPolicyAndBudget(t *testing.T) {
	c := DefaultConfig()
	c.Policy = Policy{Mode: "smart", AccountRequests: 6, RequestPrice: 0.1, MonthlyLimit: 1, DailyTokens: 100}
	r := &Record{}
	now := time.Now().UTC()
	for range 3 {
		Transition(r, "match", "", now, c)
	}
	if r.NextAt.Sub(now) != 30*time.Minute {
		t.Fatal(r.NextAt)
	}
	Transition(r, "unavailable", "上游 HTTP 429 · insufficient_quota", now, c)
	if r.Streak != 0 || r.Category != "额度不足" {
		t.Fatal(r)
	}
	var s Spending
	s.roll(now)
	s.Accounts[1] = 4
	if msg, _ := s.check(c.Policy, 1, 3, 0, now); msg == "" {
		t.Fatal("account limit ignored")
	}
	if msg, _ := s.check(c.Policy, 2, 3, 8, now); msg == "" {
		t.Fatal("reservations ignored")
	}
	s.Tokens = 100
	if msg, _ := s.check(c.Policy, 2, 3, 0, now); msg == "" {
		t.Fatal("token limit ignored")
	}
	if msg, _ := s.check(c.Policy, 1, 3, 0, now.Add(24*time.Hour)); msg != "" {
		t.Fatal(msg)
	}
}

func TestHistoryIncrementsAndRollsOverAfterRestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	read := func(s *Store, now time.Time) map[int]window {
		var windows map[int]window
		if err := json.Unmarshal(s.analytics(now), &windows); err != nil {
			t.Fatal(err)
		}
		return windows
	}
	s := open()
	now := time.Now()
	read(s, now)
	s.logRound(&Record{AccountID: 1}, now)
	s.logRound(&Record{AccountID: 1, Category: "请求超时"}, now)
	before := read(s, time.Now())[24]
	s.Close()
	s = open()
	defer s.Close()
	now = time.Now()
	for _, w := range []window{before, read(s, now)[24]} {
		if w.Accounts[1] == nil || w.Accounts[1].Total != 2 || w.Accounts[1].Passed != 1 || w.Causes["请求超时"] != 1 {
			t.Fatalf("history: %+v", w)
		}
	}
	after := read(s, now.Add(25*time.Hour))
	if len(after[24].Accounts) != 0 || after[168].Accounts[1] == nil || after[720].Accounts[1] == nil {
		t.Fatal("incorrect day rollover")
	}
	if len(read(s, now.Add(721*time.Hour))[720].Accounts) != 0 {
		t.Fatal("expired rounds retained")
	}
}

func TestReportedTokenUsage(t *testing.T) {
	stream := `data: {"type":"response.output_text.delta","delta":"123"}

data: {"type":"response.completed","response":{"status":"completed","usage":{"total_tokens":213}}}

`
	var tokens int64
	_, err := readResponsesProgress(strings.NewReader(stream), func(p SampleProgress) { tokens += p.Tokens })
	if err != nil || tokens != 213 {
		t.Fatalf("usage=%d err=%v", tokens, err)
	}
}
