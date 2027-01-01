package server

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reusing-code/kontor/backend/internal/config"
)

func cspDirective(csp, name string) string {
	for d := range strings.SplitSeq(csp, ";") {
		if key, value, _ := strings.Cut(strings.TrimSpace(d), " "); key == name {
			return value
		}
	}
	return ""
}

func TestSecurityHeaders(t *testing.T) {
	// the real page, so a change of its inline script is covered
	html, err := os.ReadFile("../../../frontend/index.html")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range map[string][]byte{"index.html": html, "app.js": []byte("1")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := newTestApp(t, func(c *config.Config) { c.StaticDir = dir })

	for _, tt := range []struct {
		name, path string
		status     int
		spa        bool
	}{
		{"index", "/", http.StatusOK, true},
		{"client route", "/contracts", http.StatusOK, true},
		{"asset", "/app.js", http.StatusOK, true},
		{"API", "/api/v1/auth/config", http.StatusOK, false},
		{"API error", "/api/v1/contracts", http.StatusUnauthorized, false},
		{"MCP error", "/mcp", http.StatusUnauthorized, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := http.Get(a.srv.URL + tt.path)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tt.status {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.status)
			}
			for key, want := range map[string]string{
				"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer",
			} {
				if got := resp.Header.Get(key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
			if got := resp.Header.Get("Content-Security-Policy"); (got != "") != tt.spa {
				t.Errorf("Content-Security-Policy = %q, want one: %v", got, tt.spa)
			}
		})
	}

	resp, err := http.Get(a.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	_, script, _ := strings.Cut(string(html), "<script>")
	script, _, _ = strings.Cut(script, "</script>")
	sum := sha256.Sum256([]byte(script))
	if got, want := cspDirective(csp, "script-src"), "'self' 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'"; got != want {
		t.Errorf("script-src = %q, want %q", got, want)
	}
	if got := cspDirective(csp, "img-src"); got != "'self' data: blob:" {
		t.Errorf("img-src = %q", got)
	}
}
