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
	return e.updateManagedTargetsLocked(next)
}

func (e *Engine) updateManagedTargetsLocked(next []Target) error {
	if e.stopped.Load() {
		return errors.New("监测已停止")
	}
	if e.managedTargetsSet && reflect.DeepEqual(e.managedTargets, next) {
		return e.resumeGroupSyncLocked()
	}
	old := map[int64]Target{}
	for _, t := range e.targetsLocked() {
		old[t.AccountID] = t
	}
	current := map[int64]Target{}
	for _, t := range next {
		current[t.AccountID] = t
	}
	if e.targetGenerations == nil {
		e.targetGenerations = map[int64]uint64{}
	}
	for id, t := range old {
		if n, ok := current[id]; !ok || n != t {
			e.invalidateTargetLocked(id)
		}
	}
	for id := range current {
		if _, ok := old[id]; !ok {
			e.invalidateTargetLocked(id)
		}
	}
	e.managedTargets = next
	e.managedTargetsSet = true
	now := time.Now().UTC()
	changed := false
	for _, target := range next {
		id := target.AccountID
		if target.Enabled && !old[id].Enabled && e.Store.State.Records[id] == nil {
			e.Store.State.Records[id] = &Record{AccountID: id, Model: target.Model, Expected: target.Expected, Status: StatusPending}
			e.Store.Event(id, "target_added", "账号已加入监测", now)
			changed = true
		}
	}
	for id, r := range e.Store.State.Records {
		t, present := current[id]
		if !present || !t.Enabled {
			if r.Status != "archived" {
				r.Status = "archived"
				r.Reason = "账号已删除、移出配置分组或取消监测；历史和隔离证据保留"
				r.RecoveryPasses = 0
				e.Store.Event(id, "target_archived", r.Reason, now)
				changed = true
			}
		} else if r.CooldownUntil.After(now) && !e.Config.Policy.DisableQuota {
			r.NextAt = r.CooldownUntil
			if r.Status == StatusArchived {
				r.Status = StatusSkipped
				r.Reason = "重新加入监测，等待冷却结束"
				e.Store.Event(id, "target_rejoined", r.Reason, now)
				changed = true
			}
		} else if r.Model != t.Model || r.Expected != t.Expected || r.Status == "archived" {
			r.Status = "pending"
			r.Category = ""
			r.Streak = 0
			r.Analysis = nil
			r.Reason = "账号加入或模型变更，重新验证"
			r.RecoveryPasses = 0
			r.NextAt = now
			e.Store.Event(id, "target_rejoined", r.Reason, now)
			changed = true
		}
	}
	if changed {
		if err := e.save(); err != nil {
			e.publishLocked(err.Error())
			return err
		}
	}
	return e.resumeGroupSyncLocked()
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
