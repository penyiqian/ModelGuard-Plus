package guard

import (
	"errors"
	"reflect"
	"sort"
	"time"
)

// targetsLocked never mutates Config; discovery and workers share only stateMu-protected snapshots.
func (e *Engine) targetsLocked() []Target {
	if e.managedTargetsSet {
		return e.managedTargets
	}
	if e.Config.SyncMembership() {
		return nil
	} // Membership must be confirmed before the first sample.
	return e.Config.Targets
}
func (e *Engine) ManagedTargets() []Target {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	return append([]Target{}, e.targetsLocked()...)
}
func (e *Engine) targetEnabledLocked(id int64) bool {
	if e.Config.SyncMembership() && e.groupSyncBlocked {
		return false
	}
	for _, t := range e.targetsLocked() {
		if t.AccountID == id {
			return t.Enabled
		}
	}
	return false
}
func (e *Engine) targetGenerationLocked(id int64) uint64 { return e.targetGenerations[id] }

// UpdateManagedTargets only changes local monitoring membership. It never patches
// an upstream account or discards held-account evidence/history.
func (e *Engine) UpdateManagedTargets(targets []Target) error {
	next := append([]Target{}, targets...)
	sort.Slice(next, func(i, j int) bool { return next[i].AccountID < next[j].AccountID })
	if len(next) > MaxTargets {
		return errors.New("分组成员超过 500 个；保留原监测目标")
	}
	for i, t := range next {
		if t.AccountID <= 0 || (i > 0 && next[i-1].AccountID == t.AccountID) {
			return errors.New("分组成员 ID 无效")
		}
	}
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	defer e.wakeScheduler()
	if e.stopped.Load() {
		return errors.New("监测已停止")
	}
	planNew := e.planNewMembers
	e.planNewMembers = false
	if e.managedTargetsSet && reflect.DeepEqual(e.managedTargets, next) {
		return e.resumeGroupSyncLocked()
	}
	old := e.targetsLocked()
	changed := e.Store.reconcileTargets(old, next, e.Config, planNew)
	// A confirmed removal must stay inactive even if the journal is unavailable.
	e.replaceTargetsLocked(old, next)
	if changed {
		if err := e.save(); err != nil {
			e.publishLocked(err.Error())
			return err
		}
	}
	return e.resumeGroupSyncLocked()
}

func targetIndex(targets []Target) map[int64]Target {
	index := make(map[int64]Target, len(targets))
	for _, target := range targets {
		index[target.AccountID] = target
	}
	return index
}

func (e *Engine) replaceTargetsLocked(old, next []Target) {
	previous, current := targetIndex(old), targetIndex(next)
	for id, target := range previous {
		if current[id] != target {
			e.invalidateTargetLocked(id)
			if cancel := e.activeCancels[id]; cancel != nil {
				cancel()
			}
		}
	}
	for id := range current {
		if _, ok := previous[id]; !ok {
			e.invalidateTargetLocked(id)
		}
	}
	e.managedTargets, e.managedTargetsSet = next, true
}

// Reset model-specific evidence without losing ownership, cooldown or the scheduled deadline.
func (r *Record) changeModel(t Target) {
	*r = Record{AccountID: t.AccountID, Model: t.Model, Expected: t.Expected, Status: StatusPending,
		Reason: "模型已变更，等待下次检测", NextAt: r.NextAt,
		QuotaObservedAt: r.QuotaObservedAt, AuthBlocked: r.AuthBlocked, AuthVersion: r.AuthVersion,
		CooldownUntil: r.CooldownUntil, QuotaWindow: r.QuotaWindow,
		Hold: r.Hold, Pending: r.Pending, PausedAt: r.PausedAt, PauseUpdatedAt: r.PauseUpdatedAt}
}

func (s *Store) reconcileTargets(old, next []Target, c Config, saved bool) bool {
	previous, current := targetIndex(old), targetIndex(next)
	now := time.Now().UTC()
	first := now
	if saved {
		first = now.Add(time.Duration(normalInterval(c, 0)) * time.Second)
	}
	changed := false
	for _, t := range next {
		id := t.AccountID
		if t.Enabled && !previous[id].Enabled && s.State.Records[id] == nil {
			s.State.Records[id] = &Record{AccountID: id, Model: t.Model, Expected: t.Expected, Status: StatusPending, NextAt: first}
			s.Event(id, "target_added", "账号已加入监测", now)
			changed = true
		}
	}
	for id, r := range s.State.Records {
		t := current[id]
		if !t.Enabled {
			if r.Status != StatusArchived {
				r.Status = StatusArchived
				r.Reason = "账号已删除、移出配置分组或取消监测；历史和隔离证据保留"
				r.RecoveryPasses = 0
				s.Event(id, "target_archived", r.Reason, now)
				changed = true
			}
			continue
		}
		rejoined := r.Status == StatusArchived
		modelChanged := r.Model != t.Model || r.Expected != t.Expected
		if modelChanged || rejoined {
			r.changeModel(t)
			if rejoined {
				r.Reason = "重新加入监测，等待下次检测"
				if !r.NextAt.After(now) {
					r.NextAt = first
				}
			}
			if r.CooldownUntil.After(now) && !c.Policy.DisableQuota {
				r.NextAt, r.Status, r.Reason = r.CooldownUntil, StatusSkipped, "等待冷却结束"
			}
			s.Event(id, "target_rejoined", r.Reason, now)
			changed = true
		}
	}
	return changed
}

// DiscoverTargets keeps previously enrolled accounts eligible for recovery
// when a plugin pause makes them unschedulable, including after restart.
func (e *Engine) DiscoverTargets(c Config, accounts []AccountOption) ([]Target, []int64, error) {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	enrolled := make(map[int64]Target)
	for _, t := range e.targetsLocked() {
		if t.Enabled {
			enrolled[t.AccountID] = t
		}
	}
	for id, r := range e.Store.State.Records {
		if (r.Hold || r.Pending) && r.Model != "" && r.Expected != "" {
			enrolled[id] = Target{AccountID: id, Model: r.Model, Expected: r.Expected, Enabled: true}
		}
	}
	return discoveredTargets(c, accounts, enrolled)
}

// TargetsForGroups requires a complete successful account discovery. Missing
// membership metadata is an error, never evidence that a group became empty.
func TargetsForGroups(c Config, accounts []AccountOption) ([]Target, []int64, error) {
	return discoveredTargets(c, accounts, nil)
}

func discoveredTargets(c Config, accounts []AccountOption, enrolled map[int64]Target) ([]Target, []int64, error) {
	groups := map[int64]bool{}
	for _, id := range c.GroupIDs {
		if id <= 0 || groups[id] {
			return nil, nil, errors.New("分组 ID 必须为唯一正整数")
		}
		groups[id] = true
	}
	excluded := make(map[int64]bool, len(c.ExcludedIDs))
	for _, id := range c.ExcludedIDs {
		excluded[id] = true
	}
	existing := map[int64]Target{}
	for _, t := range c.Targets {
		existing[t.AccountID] = t
	}
	targets := []Target{}
	pending := []int64{}
	seenAccounts := map[int64]bool{}
	for _, a := range accounts {
		if a.ID <= 0 || seenAccounts[a.ID] {
			return nil, nil, errors.New("账号列表包含无效或重复 ID；保留原监测目标")
		}
		seenAccounts[a.ID] = true
		if len(groups) > 0 && a.GroupIDs == nil {
			return nil, nil, errors.New("账号分组元数据缺失；保留原监测目标")
		}
		member := len(groups) == 0
		for _, id := range a.GroupIDs {
			if len(groups) > 0 && id <= 0 {
				return nil, nil, errors.New("账号分组元数据无效")
			}
			if groups[id] {
				member = true
			}
		}
		if !member || (!a.Supported && len(groups) > 0) {
			continue
		}
		if t, ok := existing[a.ID]; ok {
			targets = append(targets, t)
		} else if !a.Supported || (c.AutoJoin && excluded[a.ID]) {
			continue
		} else if len(groups) > 0 && c.GroupModel != "" && c.GroupExpected != "" {
			targets = append(targets, Target{AccountID: a.ID, Model: c.GroupModel, Expected: c.GroupExpected, Enabled: true})
		} else if prior, ok := enrolled[a.ID]; c.AutoJoin && ok && (!a.Schedulable || a.Status != "active") {
			targets = append(targets, prior)
		} else if c.AutoJoin && a.SuggestedModel != "" && a.SuggestedExpected != "" && a.Status == "active" && a.Schedulable {
			targets = append(targets, Target{AccountID: a.ID, Model: a.SuggestedModel, Expected: a.SuggestedExpected, Enabled: true})
		} else if len(groups) > 0 {
			pending = append(pending, a.ID)
		}
	}
	if len(groups) == 0 && !c.AutoCleanup {
		for _, t := range c.Targets {
			if !seenAccounts[t.AccountID] {
				targets = append(targets, t)
			}
		}
	}
	if len(groups) == 0 && len(targets) > MaxTargets {
		// Keep explicit choices ahead of newly discovered accounts.
		sort.SliceStable(targets, func(i, j int) bool {
			_, left := existing[targets[i].AccountID]
			_, right := existing[targets[j].AccountID]
			return left && !right
		})
		for _, t := range targets[MaxTargets:] {
			pending = append(pending, t.AccountID)
		}
		targets = targets[:MaxTargets]
	} else if len(targets)+len(pending) > MaxTargets {
		return nil, nil, errors.New("分组成员超过 500 个；保留原监测目标")
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].AccountID < targets[j].AccountID })
	sort.Slice(pending, func(i, j int) bool { return pending[i] < pending[j] })
	return targets, pending, nil
}

// SetGroupSyncBlocked retains membership/history but invalidates every in-flight
// round when its membership can no longer be verified. Same lock order as control.
func (e *Engine) SetGroupSyncBlocked(blocked bool) {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	if !e.Config.SyncMembership() || e.stopped.Load() {
		return
	}
	if !blocked {
		return
	} // Only a complete successful UpdateManagedTargets may reopen.
	if e.groupSyncBlocked {
		return
	}
	e.groupSyncBlocked = true
	if e.targetGenerations == nil {
		e.targetGenerations = map[int64]uint64{}
	}
	changed := false
	for _, t := range e.targetsLocked() {
		e.invalidateTargetLocked(t.AccountID)
		if r := e.Store.State.Records[t.AccountID]; r != nil && r.RecoveryPasses != 0 {
			r.RecoveryPasses = 0
			changed = true
		}
	}
	if changed {
		_ = e.save()
	}
	e.publishLocked("")
}
func (e *Engine) resumeGroupSyncLocked() error {
	// Reopening discovery must preserve every existing deadline.
	if e.groupSyncBlocked || e.storageError != "" {
		if err := e.save(); err != nil {
			e.publishLocked(err.Error())
			return err
		}
	}
	e.groupSyncBlocked = false
	e.wakeScheduler()
	e.publishLocked("")
	return nil
}
