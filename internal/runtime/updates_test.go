package runtime

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type updateTransport func(*http.Request) (*http.Response, error)

func (f updateTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestReleaseAndBankChecks(t *testing.T) {
	for _, tc := range []struct {
		tag, sha string
		code     int
		newer    bool
		bank     string
	}{
		{"v99.0.0", strings.Repeat("0", 40), 200, true, "上游指纹库已变化"},
		{"v0.4.5-local.3", bundledBank, 200, false, "与内置指纹库一致"},
		{"", "", 403, false, "检查失败"},
	} {
		calls := 0
		client := &http.Client{Transport: updateTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.Method != "GET" || req.URL.Host != "api.github.com" || req.URL.Scheme != "https" || req.URL.RawQuery != "" || req.Header.Get("Authorization") != "" {
				t.Fatal("unexpected request")
			}
			var body string
			switch req.URL.Path {
			case "/repos/penyiqian/ModelGuard-Plus/releases/latest":
				body = `{"tag_name":"` + tc.tag + `"}`
			case "/repos/Ikaleio/lm-detector/contents/data/unified_bank.json":
				body = `{"sha":"` + tc.sha + `"}`
			default:
				t.Fatal(req.URL.Path)
			}
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		status := checkUpdates(t.Context(), client)
		if calls != 2 || status.Checked.IsZero() || status.Latest != tc.tag || status.NewVersion != tc.newer || status.Bank != tc.bank {
			t.Fatalf("unexpected status %+v", status)
		}
	}
}
