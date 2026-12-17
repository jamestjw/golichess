package main

import (
	"runtime/debug"
	"testing"
)

func TestDescribeBuild(t *testing.T) {
	for _, tc := range []struct {
		version  string
		settings []debug.BuildSetting
		want     string
	}{
		{"v0.0.0-20261217203021-e307666d1289", nil, "e307666 (2026-12-17)"},
		{"v0.0.0-20261217203021-e307666d1289+dirty", nil, "e307666 (2026-12-17)"},
		{"(devel)", []debug.BuildSetting{{Key: "vcs.revision", Value: "a1762699b947435f"}, {Key: "vcs.time", Value: "2026-12-17T05:39:09Z"}}, "a176269 (2026-12-17)"},
		{"v1.2.0", nil, "v1.2.0"},
	} {
		if got := describeBuild(tc.version, tc.settings); got != tc.want {
			t.Errorf("describeBuild(%q) = %q, want %q", tc.version, got, tc.want)
		}
	}
}
