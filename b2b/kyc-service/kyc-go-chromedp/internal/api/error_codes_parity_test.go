package api

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every PYPSX code the KYC service emits is in docs/ERROR_CODES.md, and every one a
// partner can meet is in the partner error table (docs.pypsx.com's KYC page, which
// broker.pypsx.com's Documentation page renders). Partner report 2026-11-29:
// PYPSX-2431 was in neither partner page, with 27 other emitted codes.
func TestErrorCodesAreDocumented(t *testing.T) {
	code := regexp.MustCompile(`PYPSX-2\d{3}`)
	emitted := map[string]string{}
	for _, dir := range []string{filepath.Join("..", "..", "internal"), filepath.Join("..", "..", "cmd")} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			raw, _ := os.ReadFile(p)
			for _, c := range code.FindAllString(string(raw), -1) {
				emitted[c] = p
			}
			return nil
		})
	}
	if len(emitted) < 30 {
		t.Fatalf("found only %d codes: the walk is wrong", len(emitted))
	}
	internal, _ := os.ReadFile(filepath.Join("..", "..", "docs", "ERROR_CODES.md"))
	partner, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "website", "docs-site", "content", "kyc-api.md"))
	if err != nil {
		t.Skip("the docs site is not in this checkout")
	}
	// Codes no partner request can meet: pyPSX's own service-to-service token, the
	// operator console's test-account walk, and the team's ops-hold routes (2026-12-14,
	// /v1/internal/kyc/ops/*, docs/OPS_HOLD.md).
	operatorOnly := map[string]bool{"PYPSX-2007": true, "PYPSX-2302": true, "PYPSX-2303": true}
	for c, where := range emitted {
		if !strings.Contains(string(internal), "`"+c+"`") {
			t.Errorf("%s (%s) is not in docs/ERROR_CODES.md", c, where)
		}
		if !operatorOnly[c] && !strings.Contains(string(partner), "| `"+c+"` |") {
			t.Errorf("%s (%s) is not in the partner error table (website/docs-site/content/kyc-api.md)", c, where)
		}
	}
}
