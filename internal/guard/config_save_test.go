package guard

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cyeinfpro/ModelGuard/internal/fingerprint"
)

func TestSaveDeadlines(t *testing.T) {
	e := parallelFixture(t, 5, 1)
	c := e.CurrentConfig()
	e.Config.Targets = e.Config.Targets[:4]
	now := time.Now().UTC()
	for _, v := range e.Config.Targets {
		e.Store.State.Records[v.AccountID] = &Record{AccountID: v.AccountID, Model: v.Model, Expected: v.Expected, Status: StatusPassed, NextAt: now.Add(time.Hour), Analysis: &fingerprint.Analysis{Used: 3}}
	}
	e.Store.State.Records[2].NextAt = now.Add(-time.Minute)
	held := e.Store.State.Records[3]
	held.Hold = true
	held.CooldownUntil = now.Add(2 * time.Hour)
	for i := range c.Targets {
		c.Targets[i].Model = "gpt-6.3-astra"
	}
	c.Targets[3].Enabled = false
	if err := e.UpdateConfig(c); err != nil {
		t.Fatal(err)
	}
	records := e.Store.State.Records
	if records[1].Analysis != nil || records[1].Status != StatusPending || !records[1].NextAt.Equal(now.Add(time.Hour)) || records[1].Model != c.Targets[0].Model {
		t.Fatal(records[1])
	}
	if held.Analysis != nil || !held.Hold || !held.NextAt.Equal(held.CooldownUntil) {
		t.Fatal(held)
	}
	if records[4].Status != StatusArchived || records[5].NextAt.Before(now.Add(time.Duration(c.NormalSeconds)*time.Second)) {
		t.Fatal(records[4], records[5])
	}
	var calls []int64
	e.Evaluate = func(_ context.Context, a Account, _ Target) (*fingerprint.Analysis, string, error) {
		calls = append(calls, a.ID)
		return &fingerprint.Analysis{Decision: "match", Used: 3}, "", nil
	}
	if err := e.Tick(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []int64{2}) {
		t.Fatal(calls)
	}
	if err := e.QueueChecks("scoped", []int64{5}, false); err != nil {
		t.Fatal(err)
	}
	e.runManual(t.Context(), <-e.manualQueue)
	if !slices.Equal(calls, []int64{2, 5}) {
		t.Fatal(calls)
	}
}
func TestSaveRollbackAndRetry(t *testing.T) {
	for _, failure := range []string{"audit", "state"} {
		t.Run(failure, func(t *testing.T) {
			e, _, _, _ := fixture(t)
			c := e.CurrentConfig()
			c.Targets[0].Enabled = false
			r := &Record{AccountID: 1, Status: StatusPassed}
			e.Store.State.Records[1] = r
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.activeCancels[1] = cancel
			dir := e.Store.dir
			obstacle := filepath.Join(dir, "state.json.prev")
			if failure == "audit" {
				e.Store.dir = filepath.Join(dir, "missing")
			} else if err := os.Mkdir(obstacle, 0700); err != nil {
				t.Fatal(err)
			}
			if err := e.UpdateConfig(c); err == nil {
				t.Fatal("accepted failed save")
			}
			if !e.CurrentConfig().Targets[0].Enabled || !e.ManagedTargets()[0].Enabled || e.Store.State.Records[1] != r || r.Status != StatusPassed || ctx.Err() != nil || len(e.Store.State.Events) != 0 || len(e.Store.pendingAudit) != 0 {
				t.Fatal("failed save leaked into live state")
			}
			e.Store.dir = dir
			if failure == "state" {
				if err := os.Remove(obstacle); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.UpdateConfig(c); err != nil {
				t.Fatal(err)
			}
			if e.storageError != "" || ctx.Err() == nil || r.Status != StatusArchived || e.ManagedTargets()[0].Enabled {
				t.Fatal("retry did not commit removal")
			}
			raw, err := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
			if err != nil || strings.Count(string(raw), "config_applied") != 1 || strings.Count(string(raw), "target_archived") != 1 {
				t.Fatal(err, string(raw))
			}
		})
	}
}
