package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cyeinfpro/ModelGuard/internal/guard"
)

// Git blob for data/unified_bank.json at the revision in fingerprint/data/ORIGIN.md.
const bundledBank = "643ec421c9e0b7dbcb930807a120beea9bd02325"

type updateStatus struct {
	Checked    time.Time `json:"checked"`
	Current    string    `json:"current"`
	Latest     string    `json:"latest"`
	NewVersion bool      `json:"new_version"`
	Bank       string    `json:"bank"`
}

func versionNumbers(tag string) ([3]int, bool) {
	var result [3]int
	base, _, _ := strings.Cut(strings.TrimPrefix(tag, "v"), "-")
	parts := strings.Split(base, ".")
	if len(parts) != 3 {
		return result, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return result, false
		}
		result[i] = n
	}
	return result, true
}
func newer(latest, current string) bool {
	a, ok := versionNumbers(latest)
	b, valid := versionNumbers(current)
	if !ok || !valid {
		return false
	}
	for i, n := range a {
		if n != b[i] {
			return n > b[i]
		}
	}
	return false
}

func checkUpdates(ctx context.Context, client *http.Client) updateStatus {
	status := updateStatus{Current: Version, Checked: time.Now().UTC(), Bank: "检查失败"}
	read := func(path string, out any) bool {
		req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+path, nil)
		if err != nil {
			return false
		}
		res, err := client.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		return res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(out) == nil
	}
	var release struct {
		Tag string `json:"tag_name"`
	}
	if read("penyiqian/ModelGuard-Plus/releases/latest", &release) {
		if _, ok := versionNumbers(release.Tag); ok && len(release.Tag) < 64 {
			status.Latest = release.Tag
			status.NewVersion = newer(release.Tag, Version)
		}
	}
	var bank struct {
		SHA string `json:"sha"`
	}
	if read("Ikaleio/lm-detector/contents/data/unified_bank.json", &bank) && len(bank.SHA) == 40 {
		status.Bank = "上游指纹库已变化"
		if bank.SHA == bundledBank {
			status.Bank = "与内置指纹库一致"
		}
	}
	return status
}
func (p *Plugin) updateLoop(ctx context.Context) {
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: guard.NoRedirect}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			p.mu.RLock()
			due := !p.config.Policy.DisableUpdates && time.Since(p.updates.Checked) >= 24*time.Hour
			p.mu.RUnlock()
			if due {
				result := checkUpdates(ctx, client)
				p.mu.Lock()
				p.updates = result
				p.mu.Unlock()
			}
		}
	}
}
