package main

import (
	"runtime/debug"
	"strings"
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

func TestVersionLineShortensHashes(t *testing.T) {
	t.Setenv("BOT_RELEASE", "OxRequin v0.1.27 (built 2026-12-27)")
	got := versionLine("requin NNUE 0f0f3b0402a15d664328dc1c964cb1bac00e7eea26c9721b7e1998af4d2aa15a")
	if !strings.HasPrefix(got, "OxRequin v0.1.27 (built 2026-12-27), engine requin NNUE 0f0f3b04, golichess ") || len(got) > maxChatLen {
		t.Errorf("version line = %q (%d characters)", got, len(got))
	}
	if got := versionLine("Stockfish 17.1"); !strings.Contains(got, "engine Stockfish 17.1,") {
		t.Errorf("version line = %q", got)
	}
}
