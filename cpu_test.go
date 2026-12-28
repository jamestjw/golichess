package main

import (
	"slices"
	"testing"
)

func TestParseCPUInfo(t *testing.T) {
	for _, tc := range []struct {
		name, info       string
		models, features []string
	}{
		{
			"x86",
			"processor\t: 0\nmodel name\t: AMD Ryzen 7\nflags\t\t: fpu popcnt sse4_1 avx avx2\n\nprocessor\t: 1\nmodel name\t: AMD Ryzen 7\nflags\t\t: fpu popcnt sse4_1 avx avx2\n",
			[]string{"AMD Ryzen 7"},
			[]string{"sse4_1", "popcnt", "avx", "avx2"},
		},
		{
			"arm with two kinds of core",
			"processor\t: 0\nFeatures\t: fp asimd atomics asimddp\nCPU implementer\t: 0x41\nCPU part\t: 0xd05\n\nprocessor\t: 1\nFeatures\t: fp asimd atomics asimddp\nCPU implementer\t: 0x41\nCPU part\t: 0xd0b\n",
			[]string{"implementer 0x41 part 0xd05", "implementer 0x41 part 0xd0b"},
			[]string{"asimd", "atomics", "asimddp"},
		},
		{"unknown format", "something else\n", nil, nil},
	} {
		models, features := parseCPUInfo(tc.info)
		if !slices.Equal(models, tc.models) || !slices.Equal(features, tc.features) {
			t.Errorf("%s: parseCPUInfo = %q, %q, want %q, %q", tc.name, models, features, tc.models, tc.features)
		}
	}
}
