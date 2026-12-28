package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadTestConfig(t *testing.T, text string) (*FileConfig, error) {
	t.Helper()
	dir := t.TempDir()
	engine := filepath.Join(dir, "engine")
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(engine, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(text, "ENGINE", engine)), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadConfig(path)
}

func TestLoadConfigSingleAccount(t *testing.T) {
	t.Setenv("LICHESS_BOT_TOKEN", "from-env")
	f, err := loadTestConfig(t, "token: a\nengine: {path: ENGINE}\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Accounts) != 1 || f.Accounts[0].Token != "from-env" || f.MaxConcurrentGames != 0 || f.Accounts[0].AbortTime != 30 {
		t.Fatalf("config = %+v", f)
	}
}

func TestLoadConfigAccountsOverrideDefaults(t *testing.T) {
	t.Setenv("LICHESS_BOT_TOKEN", "ignored")
	t.Setenv("SECOND", "b")
	t.Setenv("BOT_RELEASE", "from-env")
	f, err := loadTestConfig(t, `
max_concurrent_games: 3
engine: {path: ENGINE, uci_options: {Hash: 16}}
challenge: {concurrency: 2, modes: [rated], rating_difference: 100}
accounts:
  - token: a
    release: First 1.0
    engine: {uci_options: {Hash: 64, Threads: 4}}
    challenge: {rating_difference: 500}
  - token_env: SECOND
    challenge: {concurrency: 1, modes: [casual]}
`)
	if err != nil {
		t.Fatal(err)
	}
	a, b := f.Accounts[0], f.Accounts[1]
	if f.MaxConcurrentGames != 3 || a.Token != "a" || b.Token != "b" {
		t.Errorf("limit = %d, tokens = %q %q", f.MaxConcurrentGames, a.Token, b.Token)
	}
	if a.Release != "First 1.0" || b.Release != "from-env" {
		t.Errorf("releases = %q, %q", a.Release, b.Release)
	}
	if a.Challenge.Concurrency != 2 || b.Challenge.Concurrency != 1 || a.Challenge.Modes[0] != "rated" || len(b.Challenge.Modes) != 1 || b.Challenge.Modes[0] != "casual" {
		t.Errorf("challenge = %+v, %+v", a.Challenge, b.Challenge)
	}
	if *a.Challenge.RatingDifference != 500 || *b.Challenge.RatingDifference != 100 {
		t.Error("rating_difference leaked between accounts")
	}
	if a.Engine.UCIOptions["Hash"] != 64 || b.Engine.UCIOptions["Hash"] != 16 || len(b.Engine.UCIOptions) != 1 {
		t.Errorf("uci options = %v, %v", a.Engine.UCIOptions, b.Engine.UCIOptions)
	}
}

func TestLoadConfigDefaultGameLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		want int
	}{
		"accounts":           {"accounts: [{token: a}, {token: b}]", 1},
		"accounts unlimited": {"max_concurrent_games: 0\naccounts: [{token: a}, {token: b}]", 0},
		"single account":     {"token: a\nchallenge: {concurrency: 3}", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := loadTestConfig(t, "engine: {path: ENGINE}\n"+tc.text)
			if err != nil {
				t.Fatal(err)
			}
			if f.MaxConcurrentGames != tc.want {
				t.Errorf("limit = %d, want %d", f.MaxConcurrentGames, tc.want)
			}
		})
	}
}

func TestLoadConfigRejectsBadAccounts(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"top-level token": {"token: a\nengine: {path: ENGINE}\naccounts: [{token: b}]", "instead of at the top level"},
		"no token":        {"engine: {path: ENGINE}\naccounts: [{token: a}, {}]", "accounts[1]: token is required"},
		"same token":      {"engine: {path: ENGINE}\naccounts: [{token: a}, {token: a}]", "same token"},
		"same history":    {"engine: {path: ENGINE}\nmatchmaking: {history_file: h.json}\naccounts: [{token: a}, {token: b, matchmaking: {history_file: ./h.json}}]", "same matchmaking.history_file"},
		"negative range":  {"token: a\nengine: {path: ENGINE}\nchallenge: {rating_below: -1}", "challenge.rating_below must not be negative"},
		"unknown mode":    {"token: a\nengine: {path: ENGINE}\nchallenge: {rating_range_modes: [ranked]}", "rating_range_modes must contain only"},
		"negative limit":  {"token: a\nengine: {path: ENGINE}\nmax_concurrent_games: -1", "must not be negative"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, tc.text); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
