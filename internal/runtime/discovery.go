package runtime

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/cyeinfpro/ModelGuard/internal/guard"
)

const (
	manualDiscoveryInterval = 120 * time.Second
	groupDiscoveryInterval  = 15 * time.Second
	discoveryMaxBackoff     = 300 * time.Second
)

func baseDiscoveryInterval(c guard.Config) time.Duration {
	if c.SyncMembership() {
		return groupDiscoveryInterval
	}
	return manualDiscoveryInterval
}

func discoveryDelay(c guard.Config, failures int, err error) (time.Duration, bool) {
	if err == nil {
		return baseDiscoveryInterval(c), false
	}
	var httpError *guard.AdminHTTPError
	if errors.As(err, &httpError) && (httpError.StatusCode == 401 || httpError.StatusCode == 403) {
		return baseDiscoveryInterval(c), true
	}
	// Compatibility with older permission errors and synthetic diagnostic tests.
	code := connectionErrorCode(err.Error())
	if code == "credentials_invalid" || code == "permission_denied" {
		return baseDiscoveryInterval(c), true
	}
	delay := 10 * time.Second
	for n := 1; n < failures && delay < discoveryMaxBackoff; n++ {
		delay *= 2
	}
	if delay > discoveryMaxBackoff {
		delay = discoveryMaxBackoff
	}
	if httpError != nil && httpError.RetryAfter > delay {
		delay = httpError.RetryAfter
	}
	return delay, false
}

func (p *Plugin) discoveryResultLocked(c guard.Config, err error) {
	if err == nil {
		p.discoveryFailures = 0
	} else {
		p.discoveryFailures++
	}
	p.discoveryInterval, p.discoverySuspended = discoveryDelay(c, p.discoveryFailures, err)
}

// The caller holds p.mu. A forced wake is coalesced but never downgraded by a
// later non-forced wake. Non-forced wakes only re-arm the current delay.
func (p *Plugin) wakeDiscoveryLocked(force bool) {
	if p.discoveryWake == nil {
		return
	}
	p.discoveryRefresh = p.discoveryRefresh || force
	select {
	case p.discoveryWake <- struct{}{}:
	default:
	}
}

func (p *Plugin) discoveryLoop(ctx context.Context, _ guard.Config) {
	p.mu.RLock()
	wake := p.discoveryWake
	p.mu.RUnlock()
	refresh := true
	for {
		if err := ctx.Err(); err != nil {
			return
		}
		p.mu.Lock()
		c := p.config
		if p.discoveryRefresh {
			refresh = true
			p.discoveryRefresh = false
		}
		delay, suspended := p.discoveryInterval, p.discoverySuspended
		p.mu.Unlock()
		if delay <= 0 {
			delay = baseDiscoveryInterval(c)
		}
		if strings.TrimSpace(c.AdminKey) == "" {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				refresh = true
				continue
			}
		}
		if refresh {
			_, _ = p.refreshAccounts(ctx, c)
			refresh = false
			continue
		}
		if suspended {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				continue
			}
		} else {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-wake:
				timer.Stop()
			case <-timer.C:
				refresh = true
			}
		}
	}
}

// A missing list entry may be a permissions change. Only a separate account
// lookup returning HTTP 404 permits pruning the host's saved selection.
func confirmedDeleted(ctx context.Context, admin *guard.AdminClient, targets []guard.Target, accounts []guard.AccountOption) []int64 {
	visible := make(map[int64]bool, len(accounts))
	for _, a := range accounts {
		visible[a.ID] = true
	}
	var deleted []int64
	for _, t := range targets {
		if visible[t.AccountID] {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		_, err := admin.Account(ctx, t.AccountID)
		var failure *guard.AdminHTTPError
		if errors.As(err, &failure) && failure.StatusCode == 404 {
			deleted = append(deleted, t.AccountID)
		}
	}
	return deleted
}
