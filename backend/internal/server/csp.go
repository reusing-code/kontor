package server

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

var inlineScript = regexp.MustCompile(`(?is)<script>(.*?)</script>`)

// spaCSP is the policy of the SPA. The inline scripts of index.html (the
// theme, set before the first paint) are allowed by their hash, taken from
// the file that is served, so the policy cannot go stale.
func spaCSP(static fs.FS) (string, error) {
	html, err := fs.ReadFile(static, "index.html")
	if err != nil {
		return "", fmt.Errorf("reading index.html: %w", err)
	}
	scripts := []string{"'self'"}
	for _, m := range inlineScript.FindAllSubmatch(html, -1) {
		sum := sha256.Sum256(m[1])
		scripts = append(scripts, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return "default-src 'self'; script-src " + strings.Join(scripts, " ") + "; " +
		"style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; " +
		"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'", nil
}
