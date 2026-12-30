package pgbenchlog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The two boundary jumps reproduce the p95 and p99 rounding differences
// seen in 6,400-row PostgreSQL 17 logs. Use the same values for lag so a
// verifier cannot accidentally use different arithmetic for the two fields.
func TestReplayPortablePercentiles(t *testing.T) {
	var rows strings.Builder
	for i := 0; i < 6400; i++ {
		x := 251
		switch {
		case i >= 6336:
			x = 3777
		case i >= 6335:
			x = 3774
		case i >= 6080:
			x = 252
		}
		fmt.Fprintf(&rows, "0 %d %d 0 1700000000 %d %d\n", i+1, x, i, x)
	}
	path := filepath.Join(t.TempDir(), "pgbench.log")
	if err := os.WriteFile(path, []byte(rows.String()), 0600); err != nil {
		t.Fatal(err)
	}
	opts := Options{ScheduleLag: true}
	paths := []string{path}
	canonical, err := ParseFiles(paths, opts)
	if err != nil {
		t.Fatal(err)
	}
	if canonical.ParserVersion != "1.2.0" {
		t.Fatal(canonical.ParserVersion)
	}
	for _, tc := range []struct {
		version, arch string
		p95, p99      float64
	}{
		{"1.1.0", "arm64", 251.04999999999973, 3774.0299999999997},
		{"1.1.0", "amd64", 251.04999999999927, 3774.0300000000007},
		{"1.2.0", "arm64", 251.04999999999927, 3774.0300000000007},
		{"1.2.0", "amd64", 251.04999999999927, 3774.0300000000007},
	} {
		t.Run(tc.version+"-"+tc.arch, func(t *testing.T) {
			r, err := ReplayFiles(paths, opts, tc.version, tc.arch)
			if err != nil {
				t.Fatal(err)
			}
			if r.ParserVersion != tc.version || r.Completed != 6400 {
				t.Fatal(r)
			}
			for _, d := range []*Distribution{r.LatencyUS, r.ScheduleLagUS} {
				if d == nil || d.P95 != tc.p95 || d.P99 != tc.p99 || d.P50 != 251 {
					t.Fatalf("wrong distribution: %+v", d)
				}
			}
		})
	}
	if _, err := ReplayFiles(paths, opts, "unknown", "arm64"); err == nil {
		t.Fatal("accepted unsupported parser")
	}
}
