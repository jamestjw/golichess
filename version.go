package main

import (
	"os"
	"regexp"
	"runtime/debug"
	"strings"
	"time"
)

var pseudoVersion = regexp.MustCompile(`-(\d{14})-([0-9a-f]{12})$`)

var longHash = regexp.MustCompile(`\b([0-9a-fA-F]{8})[0-9a-fA-F]{8,}\b`)

func golichessVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	return describeBuild(info.Main.Version, info.Settings)
}

func describeBuild(version string, settings []debug.BuildSetting) string {
	var rev, at string
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.time":
			at = s.Value
		}
	}
	if rev != "" {
		v := rev[:min(7, len(rev))]
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			v += " (" + t.Format(time.DateOnly) + ")"
		}
		return v
	}
	version = strings.TrimSuffix(version, "+dirty")
	if m := pseudoVersion.FindStringSubmatch(version); m != nil {
		if t, err := time.Parse("20060102150405", m[1]); err == nil {
			return m[2][:7] + " (" + t.Format(time.DateOnly) + ")"
		}
	}
	return version
}

func versionLine(engineName string) string {
	parts := []string{}
	if release := os.Getenv("BOT_RELEASE"); release != "" {
		parts = append(parts, release)
	}
	parts = append(parts, "engine "+longHash.ReplaceAllString(engineName, "$1"), "golichess "+golichessVersion())
	return strings.Join(parts, ", ")
}
