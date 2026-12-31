package guard

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"sort"
	"strings"
	"time"
)

func containsTargets(next, previous []Target) bool {
	byID := map[int64]Target{}
	for _, t := range next {
		byID[t.AccountID] = t
	}
	for _, t := range previous {
		if byID[t.AccountID] != t {
			return false
		}
	}
	return true
}

func configChanges(old, next Config) string {
	var changes []string
	change := func(label string, before, after any) {
		if before != after {
			changes = append(changes, fmt.Sprintf("%s %v → %v", label, before, after))
		}
	}
	switches := map[bool]string{true: "开", false: "关"}
	change("定时巡检", switches[old.Enabled], switches[next.Enabled])
	change("自动加入", switches[old.AutoJoin], switches[next.AutoJoin])
	change("自动清理", switches[old.AutoCleanup], switches[next.AutoCleanup])
	change("自动暂停", switches[old.AutoPause], switches[next.AutoPause])
	change("自动恢复", switches[old.AutoRecover], switches[next.AutoRecover])
	change("家族匹配", switches[old.FamilyMatch], switches[next.FamilyMatch])
	change("并发", old.Concurrency, next.Concurrency)
	change("巡检秒数", old.NormalSeconds, next.NormalSeconds)
	change("失败重试秒数", old.RetrySeconds, next.RetrySeconds)
	change("每日请求上限", old.DailyRequests, next.DailyRequests)
	change("单账号每日请求上限", old.Policy.AccountRequests, next.Policy.AccountRequests)
	change("每日 Token 上限", old.Policy.DailyTokens, next.Policy.DailyTokens)
	change("每月预估费用上限", old.Policy.MonthlyLimit, next.Policy.MonthlyLimit)
	change("请求估价", old.Policy.RequestPrice, next.Policy.RequestPrice)
	change("额度保护", switches[!old.Policy.DisableQuota], switches[!next.Policy.DisableQuota])
	change("使用额度重置时间", switches[!old.Policy.IgnoreQuotaReset], switches[!next.Policy.IgnoreQuotaReset])
	change("重置缓冲分钟", orDefault(old.Policy.BufferMinutes, 5), orDefault(next.Policy.BufferMinutes, 5))
	change("兜底冷却小时", orDefault(old.Policy.FallbackHours, 5), orDefault(next.Policy.FallbackHours, 5))
	change("限流初始分钟", orDefault(old.Policy.LimitMinutes, 15), orDefault(next.Policy.LimitMinutes, 15))
	change("批量跳过冷却", switches[!old.Policy.AllowBulkRetry], switches[!next.Policy.AllowBulkRetry])
	change("允许强制检测", switches[!old.Policy.DisableForce], switches[!next.Policy.DisableForce])
	change("重启保留冷却", switches[!old.Policy.ForgetCooldown], switches[!next.Policy.ForgetCooldown])
	change("自动检查更新", switches[!old.Policy.DisableUpdates], switches[!next.Policy.DisableUpdates])
	modes := map[string]string{"": "固定", "smart": "智能", "saving": "节省"}
	change("巡检模式", modes[old.Policy.Mode], modes[next.Policy.Mode])
	if !maps.Equal(old.Providers, next.Providers) {
		changes = append(changes, "供应商标注已更新")
	}
	if !slices.Equal(old.Targets, next.Targets) {
		changes = append(changes, fmt.Sprintf("账号设置已更新（%d → %d 条）", len(old.Targets), len(next.Targets)))
	}
	if len(changes) == 0 {
		return "监测策略已更新"
	}
	return strings.Join(changes, " · ")
}

func cloneConfig(c Config) Config {
	c.Targets = append([]Target(nil), c.Targets...)
	c.Providers = maps.Clone(c.Providers)
	c.ManualIDs = slices.Clone(c.ManualIDs)
	c.ExcludedIDs = slices.Clone(c.ExcludedIDs)
	c.GroupIDs = append([]int64(nil), c.GroupIDs...)
	return c
}
func (e *Engine) CurrentConfig() Config {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	return cloneConfig(e.Config)
}
func (e *Engine) wakeScheduler() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}
func (e *Engine) invalidateTargetLocked(id int64) {
	if e.targetGenerations == nil {
		e.targetGenerations = map[int64]uint64{}
	}
	e.targetGenerations[id]++
	if cancel := e.controlCancels[id]; cancel != nil {
		cancel()
	}
}

// UpdateConfig atomically replaces soft settings under the same lock used by
// decisions. Active samples retain their captured timeout; their next decision
// reads the current switches, and changed target generations discard old results.
func (e *Engine) UpdateConfig(c Config) error {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	defer e.wakeScheduler()
	if e.stopped.Load() || e.Suspended.Load() {
		return errors.New("监测正在应用配置或已停止")
	}
	old := e.Config
	if old.AdminURL != c.AdminURL || old.AdminKey != c.AdminKey || old.DataDir != c.DataDir {
		return errors.New("连接或状态目录变更需要重新启动监测")
	}
	if c.Concurrency < 1 || c.Concurrency > 8 || c.DailyRequests < 3 || c.TimeoutSeconds < 10 {
		return errors.New("配置值超出允许范围")
	}
	c = cloneConfig(c)
	scopeChanged := old.AutoJoin != c.AutoJoin || old.AutoCleanup != c.AutoCleanup || !slices.Equal(old.ExcludedIDs, c.ExcludedIDs) || !slices.Equal(old.GroupIDs, c.GroupIDs) || old.GroupModel != c.GroupModel || old.GroupExpected != c.GroupExpected
	oldTargets := e.targetsLocked()
	// Workers hold record pointers across network I/O. Stage the edits, then
	// copy committed values into the original objects under stateMu.
	original := e.Store.State
	staged := e.Store.snapshotState()
	staged.Manual = original.Manual
	e.Store.State = staged
	pending := slices.Clone(e.Store.pendingAudit)
	auditOffset, auditCount := e.Store.auditBytes, e.Store.auditCount
	var next []Target
	if !c.SyncMembership() {
		next = slices.Clone(c.Targets)
		sort.Slice(next, func(i, j int) bool { return next[i].AccountID < next[j].AccountID })
		e.Store.reconcileTargets(oldTargets, next, c, true)
	}
	now := time.Now().UTC()
	reschedule := old.NormalSeconds != c.NormalSeconds || old.RetrySeconds != c.RetrySeconds || old.RecoverySpacingSeconds != c.RecoverySpacingSeconds || old.QuarantineSeconds != c.QuarantineSeconds || old.Policy.Mode != c.Policy.Mode || old.Policy.MinSeconds != c.Policy.MinSeconds || old.Policy.MaxSeconds != c.Policy.MaxSeconds
	for id, r := range e.Store.State.Records {
		if r.CooldownUntil.After(now) {
			if !c.Policy.DisableQuota {
				r.NextAt = r.CooldownUntil
				continue
			}
			r.CooldownUntil, r.QuotaWindow, r.NextAt = time.Time{}, "", now
		}
		if r.Category == "预算不足" && (old.DailyRequests != c.DailyRequests || old.Policy != c.Policy) {
			r.NextAt = now
			continue
		}
		if !reschedule || r.Status == StatusPending || r.Category == "预算不足" {
			continue
		}
		if e.inFlight[id] || r.CheckedAt.IsZero() || r.Status == StatusArchived {
			continue
		}
		interval := c.RetrySeconds
		switch r.Status {
		case StatusPassed:
			interval = normalInterval(c, r.Streak)
		case StatusQuarantined, StatusRecoveryReady:
			interval = c.QuarantineSeconds
		}
		// A settings-only save must not reset completed-round timing to now.
		r.NextAt = r.CheckedAt.Add(time.Duration(interval) * time.Second)
		if r.Hold && r.RecoveryPasses == 1 && c.RecoverySpacingSeconds > 0 {
			if spacing := r.RecoveryAt.Add(time.Duration(c.RecoverySpacingSeconds) * time.Second); spacing.After(r.NextAt) {
				r.NextAt = spacing
			}
		}
		if r.Status == StatusBlocked && e.Store.State.Day == now.Format("2006-01-02") && e.Store.State.Requests+e.reservedRequests >= c.DailyRequests {
			r.NextAt = nextBudgetReset(now)
		}
	}
	e.Store.Event(0, "config_applied", configChanges(old, c), now)
	if err := e.save(); err != nil {
		e.Store.State = original
		e.Store.rollbackConfigAudit(pending, auditOffset, auditCount)
		e.publishLocked("")
		return err
	}
	for id, r := range original.Records {
		*r = *staged.Records[id]
		staged.Records[id] = r
	}
	e.Config = c
	e.planNewMembers = c.SyncMembership() && (e.planNewMembers || scopeChanged || !slices.Equal(old.Targets, c.Targets))
	if !c.SyncMembership() {
		e.replaceTargetsLocked(oldTargets, next)
		e.groupSyncBlocked = false
	} else if scopeChanged || !containsTargets(c.Targets, old.Targets) {
		for _, target := range oldTargets {
			e.invalidateTargetLocked(target.AccountID)
		}
		e.groupSyncBlocked = true
		e.managedTargets, e.managedTargetsSet = oldTargets, true
	}
	if old.AutoPause != c.AutoPause || old.AutoRecover != c.AutoRecover {
		for _, cancel := range e.controlCancels {
			cancel()
		}
	}
	e.publishLocked("")
	return nil
}

// StopCurrent cancels requests and pending manual work without changing any
// existing account pause. Automatic monitoring resumes at its next retry time.
func (e *Engine) StopCurrent() bool {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	defer e.wakeScheduler()
	stopped := len(e.activeCancels) > 0 || e.ManualBusy.Load() || e.BatchBusy.Load()
	e.stopEpoch++
	now := time.Now().UTC()
	for id, cancel := range e.activeCancels {
		e.invalidateTargetLocked(id)
		cancel()
	}
	for _, cancel := range e.controlCancels {
		cancel()
	}
	for _, t := range e.targetsLocked() {
		if !t.Enabled {
			continue
		}
		r := e.Store.State.Records[t.AccountID]
		if r == nil {
			r = &Record{AccountID: t.AccountID, Model: t.Model, Expected: t.Expected, Status: StatusPending}
			e.Store.State.Records[t.AccountID] = r
		}
		if !r.NextAt.After(now) || e.inFlight[t.AccountID] {
			r.NextAt = now.Add(time.Duration(e.Config.RetrySeconds) * time.Second)
		}
	}
	if run := e.Store.State.Manual; run != nil && (run.Status == "queued" || run.Status == "running") {
		run.Status = "interrupted"
		run.FinishedAt = now
		run.CurrentID = 0
		run.CurrentIDs = nil
		run.Message = "当前检测已停止；已有暂停保持不变"
	}
	for len(e.manualQueue) > 0 {
		<-e.manualQueue
	}
	e.ManualQueued.Store(false)
	e.ManualBusy.Store(false)
	e.manualTargets = nil
	e.Store.Event(0, "checks_stopped", "用户停止当前检测；已有暂停保持不变", now)
	if err := e.save(); err != nil {
		e.publishLocked(err.Error())
	} else {
		e.publishLocked("")
	}
	return stopped
}

func transientControlError(err error) bool {
	var connection *AdminConnectionError
	if errors.As(err, &connection) {
		return true
	}
	var response *AdminHTTPError
	if errors.As(err, &response) {
		return response.StatusCode == 429 || response.StatusCode >= 500
	}
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}
