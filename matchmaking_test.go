package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeMatchServer struct {
	mu         sync.Mutex
	challenges []url.Values
	targets    []string
	cancelled  []string
	lookups    int
	reply      func(w http.ResponseWriter)
	bots       []string
	onlineNb   string
}

func (f *fakeMatchServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	switch {
	case path == "/api/bot/online":
		f.lookups++
		f.onlineNb = r.URL.Query().Get("nb")
		bots := f.bots
		if bots == nil {
			bots = []string{
				`{"id":"testbot","username":"TestBot","perfs":{"blitz":{"rating":1500,"games":10}}}`,
				`{"id":"good","username":"Good","perfs":{"blitz":{"rating":1550,"games":10}}}`,
				`{"id":"strong","username":"Strong","perfs":{"blitz":{"rating":1700,"games":10}}}`,
				`{"id":"fresh","username":"Fresh","perfs":{"blitz":{"rating":1500,"games":0}}}`,
				`{"id":"blocked","username":"Blocked","perfs":{"blitz":{"rating":1500,"games":10}}}`,
			}
		}
		for _, line := range bots {
			fmt.Fprintln(w, line)
		}
	case strings.HasPrefix(path, "/api/user/"):
		fmt.Fprint(w, `{"blocking":false}`)
	case strings.HasSuffix(path, "/cancel"):
		f.cancelled = append(f.cancelled, strings.Split(path, "/")[3])
		fmt.Fprint(w, `{"ok":true}`)
	case strings.HasPrefix(path, "/api/challenge/"):
		r.ParseForm()
		f.challenges = append(f.challenges, r.PostForm)
		f.targets = append(f.targets, strings.TrimPrefix(path, "/api/challenge/"))
		if f.reply != nil {
			f.reply(w)
			return
		}
		fmt.Fprintf(w, `{"id":"c%d"}`, len(f.challenges))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeMatchServer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.challenges)
}

func newTestMatchmaker(t *testing.T, f *fakeMatchServer, filter string) (*Matchmaker, *time.Time) {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := defaultConfig()
	diff := 100
	cfg.Challenge.BlockList = []string{"blocked"}
	cfg.Matchmaking = MatchmakingConfig{
		AllowMatchmaking:          true,
		ChallengeTimeout:          1,
		ChallengeInitialTime:      []int{180},
		ChallengeIncrement:        []int{2},
		ChallengeMode:             "rated",
		OpponentMinRating:         600,
		OpponentMaxRating:         4000,
		OpponentRatingDifference:  &diff,
		RatingPreference:          "none",
		ChallengeFilter:           filter,
		IncludeChallengeBlockList: true,
	}
	li, _ := NewClient(srv.URL+"/", "tok")
	clock := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	profile := Profile{ID: "testbot", Username: "TestBot", Perfs: map[string]Perf{"blitz": {Rating: 1500}}}
	m := NewMatchmaker(&cfg, li, profile)
	m.now = func() time.Time { return clock }
	m.lastChallenge, m.lastGameEnded, m.lastProfile = clock, clock, clock
	return m, &clock
}

func TestMatchmakingChallengesSuitableBot(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "coarse")
	ctx := context.Background()

	*clock = clock.Add(30 * time.Second)
	m.Tick(ctx, 0)
	if f.count() != 0 {
		t.Fatal("challenged before challenge_timeout passed")
	}

	*clock = clock.Add(time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatalf("got %d challenges, want 1", f.count())
	}
	got := f.challenges[0]
	if f.targets[0] != "Good" || got.Get("rated") != "true" || got.Get("clock.limit") != "180" ||
		got.Get("clock.increment") != "2" || got.Get("variant") != "standard" {
		t.Fatalf("challenged %s with %v", f.targets[0], got)
	}

	*clock = clock.Add(30 * time.Second)
	m.Tick(ctx, 0)
	if len(f.cancelled) != 1 || f.cancelled[0] != "c1" {
		t.Fatalf("cancelled = %v, want [c1]", f.cancelled)
	}
	if f.count() != 1 {
		t.Fatal("challenged again within a minute")
	}

	*clock = clock.Add(31 * time.Second)
	m.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatal("challenged again within two minutes of an unanswered challenge")
	}

	*clock = clock.Add(time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 2 {
		t.Fatalf("got %d challenges, want 2", f.count())
	}

	m.history.record("good").Streak = 0
	m.Declined(&Challenge{
		ID: "c2", Speed: "blitz", Rated: true, DeclineReasonKey: "later",
		Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
	})
	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 2 {
		t.Fatal("challenged a bot that declined today")
	}

	*clock = clock.Add(25 * time.Hour)
	m.Tick(ctx, 0)
	if f.count() != 3 {
		t.Fatal("decline filter did not expire after a day")
	}
}

func TestMatchmakingDoesNotChallengeOwnAccounts(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	separateAccounts([]*Bot{
		{mm: m, profile: &m.profile},
		{mm: &Matchmaker{now: m.now, filters: map[filterKey]time.Time{}}, profile: &Profile{Username: "Good"}},
	})
	*clock = clock.Add(2 * time.Minute)
	m.Tick(context.Background(), 0)
	if f.count() != 0 {
		t.Fatalf("challenged own account: %v", f.targets)
	}
}

func TestMatchmakingStopsAtDailyLimit(t *testing.T) {
	f := &fakeMatchServer{reply: func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":"Too many games","ratelimit":{"key":"bot.vsBot.day","seconds":3600}}`)
	}}
	m, clock := newTestMatchmaker(t, f, "none")
	ctx := context.Background()

	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatalf("got %d challenges, want 1", f.count())
	}
	*clock = clock.Add(30 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatal("challenged during the daily limit")
	}
	f.reply = nil
	*clock = clock.Add(31 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 2 {
		t.Fatal("did not challenge after the daily limit ended")
	}
}

func TestMatchmakingBacksOffWhenRateLimited(t *testing.T) {
	f := &fakeMatchServer{reply: func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":"Too many requests. Try again later."}`)
	}}
	m, clock := newTestMatchmaker(t, f, "none")
	ctx := context.Background()

	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	*clock = clock.Add(4 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatalf("got %d challenges within the first backoff, want 1", f.count())
	}
	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 2 {
		t.Fatalf("got %d challenges after the first backoff, want 2", f.count())
	}
	*clock = clock.Add(9 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 2 {
		t.Fatal("backoff did not double")
	}
	f.reply = nil
	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 3 {
		t.Fatalf("got %d challenges after the second backoff, want 3", f.count())
	}
	if m.backoff != 0 {
		t.Fatal("backoff not reset after a successful challenge")
	}
}

func TestMatchmakingWaitsForGames(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	*clock = clock.Add(2 * time.Minute)
	m.Tick(context.Background(), 1)
	if f.count() != 0 {
		t.Fatal("challenged while a game was running")
	}
}

func TestMatchmakingSkipsBotsThatKeepRefusing(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	path := filepath.Join(t.TempDir(), "history.json")
	m.history = loadHistory(path, slog.Default())
	ctx := context.Background()
	decline := func(reason string) {
		t.Helper()
		*clock = clock.Add(9 * time.Minute)
		m.Tick(ctx, 0)
		id := fmt.Sprintf("c%d", f.count())
		if m.challengeID != id {
			t.Fatalf("challenge %s was not sent", id)
		}
		m.Declined(&Challenge{
			ID: id, Speed: "blitz", Rated: true, DeclineReasonKey: reason,
			Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
		})
	}

	decline("generic")
	decline("tooFast")
	*clock = clock.Add(9 * time.Minute)
	m.Tick(ctx, 0)
	m.Tick(ctx, 0)
	*clock = clock.Add(30 * time.Second)
	m.Tick(ctx, 0)
	if len(f.cancelled) != 1 {
		t.Fatalf("cancelled = %v, want one unanswered challenge", f.cancelled)
	}
	sent := f.count()
	*clock = clock.Add(9 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != sent {
		t.Fatal("challenged a bot after two refusals in a row")
	}
	if !loadHistory(path, slog.Default()).skipped("Good", *clock) {
		t.Fatal("skip was not saved to the history file")
	}

	*clock = clock.Add(7 * 24 * time.Hour)
	m.Tick(ctx, 0)
	if f.count() != sent+1 {
		t.Fatal("did not challenge the bot after the skip ended")
	}
	m.Started(m.challengeID)
	r := loadHistory(path, slog.Default()).Opponents["good"]
	if r.Accepted != 1 || r.Refused != 2 || r.Streak != 0 || !r.SkipUntil.IsZero() {
		t.Fatalf("record after an accepted challenge = %+v", r)
	}
}

func TestMatchmakingSkipsBotsThatDoNotPlayBots(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	ctx := context.Background()
	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	m.Declined(&Challenge{
		ID: m.challengeID, Speed: "blitz", Rated: true, DeclineReasonKey: "noBot",
		Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
	})
	*clock = clock.Add(80 * 24 * time.Hour)
	m.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatal("challenged a bot that does not play bots")
	}
	*clock = clock.Add(11 * 24 * time.Hour)
	m.Tick(ctx, 0)
	if f.count() != 2 {
		t.Fatal("skip did not end after 90 days")
	}
}

func TestMatchmakingSkipsBotsWhoseDeclinesCannotBeMet(t *testing.T) {
	for _, tc := range []struct {
		mode, reason string
		skipped      bool
	}{
		{"rated", "casual", true},
		{"rated", "variant", true},
		{"random", "casual", false},
		{"rated", "tooFast", false},
	} {
		t.Run(tc.mode+"/"+tc.reason, func(t *testing.T) {
			f := &fakeMatchServer{}
			m, clock := newTestMatchmaker(t, f, "none")
			m.cfg.ChallengeMode = tc.mode
			ctx := context.Background()
			for range 2 {
				*clock = clock.Add(8 * time.Minute)
				m.Tick(ctx, 0)
				m.Declined(&Challenge{
					ID: m.challengeID, Speed: "blitz", Rated: true, DeclineReasonKey: tc.reason,
					Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
				})
			}
			if got := m.history.skipped("Good", *clock); got != tc.skipped {
				t.Fatalf("skipped = %v after 2 %q declines with challenge_mode %q, want %v", got, tc.reason, tc.mode, tc.skipped)
			}
		})
	}
}

func TestMatchmakingRatingRange(t *testing.T) {
	m, _ := newTestMatchmaker(t, &fakeMatchServer{}, "none")
	below, above := 300, 800
	for _, tc := range []struct {
		name           string
		below, above   *int
		speed          string
		wantLo, wantHi int
	}{
		{"difference only", nil, nil, "blitz", 1400, 1600},
		{"above overrides", nil, &above, "blitz", 1400, 2300},
		{"both sides", &below, &above, "blitz", 1200, 2300},
		{"no rating at that speed", &below, &above, "bullet", 600, 4000},
	} {
		m.cfg.OpponentRatingBelow, m.cfg.OpponentRatingAbove = tc.below, tc.above
		if lo, hi := m.ratingRange(tc.speed); lo != tc.wantLo || hi != tc.wantHi {
			t.Errorf("%s: range = %d-%d, want %d-%d", tc.name, lo, hi, tc.wantLo, tc.wantHi)
		}
	}
}

func TestMatchmakingRemembersOpponentDailyLimit(t *testing.T) {
	f := &fakeMatchServer{reply: func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"Good played 100 games against other bots today","ratelimit":{"key":"bot.vsBot.day","seconds":14258}}`)
	}}
	m, clock := newTestMatchmaker(t, f, "none")
	path := filepath.Join(t.TempDir(), "history.json")
	m.history = loadHistory(path, slog.Default())
	ctx := context.Background()

	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 1 || f.targets[0] != "Good" {
		t.Fatalf("targets = %v, want [Good]", f.targets)
	}

	restarted := loadHistory(path, slog.Default())
	until := clock.Add(14258 * time.Second)
	if !restarted.skipped("Good", until.Add(-time.Second)) || restarted.skipped("Good", until) {
		t.Fatalf("Good is not skipped until %v after a restart: %+v", until, restarted.Opponents["good"])
	}
	if r := restarted.Opponents["good"]; r.Refused != 0 || r.Streak != 0 {
		t.Fatalf("a daily limit counted as a refusal: %+v", r)
	}

	f.reply = nil
	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatalf("challenged Good during its daily limit: %v", f.targets)
	}
	*clock = until
	m.Tick(ctx, 0)
	if f.count() != 2 || f.targets[1] != "Good" {
		t.Fatalf("targets = %v, want Good again after its limit", f.targets)
	}
}

func TestMatchmakingDoesNotRechallengeAfterTimeControlDecline(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "fine")
	ctx := context.Background()
	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatalf("got %d challenges, want 1", f.count())
	}
	m.Declined(&Challenge{
		ID: m.challengeID, Speed: "blitz", Rated: true, DeclineReasonKey: "timeControl",
		Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
	})
	for range 5 {
		*clock = clock.Add(2 * time.Minute)
		m.Tick(ctx, 0)
	}
	if f.count() != 1 {
		t.Fatalf("targets = %v, want no new challenge to Good at a speed it declined", f.targets)
	}
}

func TestMatchmakingPicksAClockWithSuitableBots(t *testing.T) {
	f := &fakeMatchServer{bots: []string{
		`{"id":"good","username":"Good","perfs":{"bullet":{"rating":1550,"games":10},"blitz":{"rating":1550,"games":10}}}`,
		`{"id":"blitzer","username":"Blitzer","perfs":{"blitz":{"rating":1550,"games":10}}}`,
	}}
	m, clock := newTestMatchmaker(t, f, "fine")
	m.cfg.ChallengeInitialTime = []int{60, 180}
	m.cfg.ChallengeIncrement = []int{1, 2}
	m.profile.Perfs["bullet"] = Perf{Rating: 1500}
	ctx := context.Background()
	m.Declined(&Challenge{
		ID: "old", Speed: "bullet", Rated: true, DeclineReasonKey: "timeControl",
		Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
	})
	for i := range 20 {
		*clock = clock.Add(2 * time.Minute)
		m.Tick(ctx, 0)
		if f.count() != i+1 {
			t.Fatalf("tick %d sent no challenge although blitz bots were online", i)
		}
		if got := f.challenges[i].Get("clock.limit"); got != "180" {
			t.Fatalf("challenged %s at %s+%s, a bullet clock nobody online will play", f.targets[i], got, f.challenges[i].Get("clock.increment"))
		}
		m.Started(m.challengeID)
	}
}

func TestMatchmakingPicksAModeTheBotPlays(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "fine")
	m.cfg.ChallengeMode = "random"
	ctx := context.Background()
	m.Declined(&Challenge{
		ID: "old", Speed: "blitz", Rated: true, DeclineReasonKey: "casual",
		Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
	})
	for i := range 20 {
		*clock = clock.Add(2 * time.Minute)
		m.Tick(ctx, 0)
		if f.count() != i+1 {
			t.Fatalf("tick %d sent no challenge although Good plays casual games", i)
		}
		if got := f.challenges[i].Get("rated"); got != "false" {
			t.Fatalf("sent a rated challenge to Good after it declined one with reason casual")
		}
		m.Started(m.challengeID)
	}
}

func TestMatchmakingRemembersDeclineFiltersAcrossRestarts(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "coarse")
	path := filepath.Join(t.TempDir(), "history.json")
	m.history = loadHistory(path, slog.Default())
	ctx := context.Background()

	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	m.Declined(&Challenge{
		ID: m.challengeID, Speed: "blitz", Rated: true, DeclineReasonKey: "timeControl",
		Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
	})

	restarted, restartedClock := newTestMatchmaker(t, f, "coarse")
	restarted.history = loadHistory(path, slog.Default())
	*restartedClock = clock.Add(2 * time.Minute)
	restarted.Tick(ctx, 0)
	if f.count() != 1 {
		t.Fatalf("challenged %v after a restart, want only the declined challenge", f.targets)
	}
}

func TestMatchmakingBacksOffRepeatedSpeedDeclines(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "fine")
	ctx := context.Background()
	decline := func() {
		t.Helper()
		m.Declined(&Challenge{
			ID: m.challengeID, Speed: "blitz", Rated: true, DeclineReasonKey: "timeControl",
			Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
		})
	}

	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	decline()
	if !m.filtered("Good", "blitz") {
		t.Fatal("Good is not filtered for blitz after a blitz decline")
	}
	*clock = clock.Add(25 * time.Hour)
	if m.filtered("Good", "blitz") {
		t.Fatal("first blitz decline filtered Good for more than a day")
	}
	m.Tick(ctx, 0)
	decline()
	*clock = clock.Add(25 * time.Hour)
	if !m.filtered("Good", "blitz") {
		t.Fatal("second blitz decline in a row did not filter Good for longer than a day")
	}
	*clock = clock.Add(24 * time.Hour)
	if m.filtered("Good", "blitz") {
		t.Fatal("second blitz decline filtered Good for more than 2 days")
	}
	if m.filtered("Good", "") || m.filtered("Good", "bullet") || m.history.skipped("Good", *clock) {
		t.Fatal("blitz declines filtered Good for other speeds")
	}
}

func TestMatchmakingReadsHistoryWithoutDeclines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	old := `{"opponents":{"good":{"accepted":2,"refused":3,"streak":3,"last_refusal":"unanswered","skip_until":"2026-01-08T12:00:00Z"}}}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	h := loadHistory(path, slog.Default())
	if !h.skipped("Good", now) || h.filtered("Good", "bullet", now) {
		t.Fatalf("old history loaded as %+v", h.Opponents["good"])
	}
	h.declined("Good", "bullet", "declined: timeControl", now)
	if r := loadHistory(path, slog.Default()).Opponents["good"]; r.Accepted != 2 || r.Streak != 3 || r.Declines["bullet"].Count != 1 {
		t.Fatalf("record after a decline = %+v", r)
	}
}

func TestMatchmakingWaitsLongerAfterEachMiss(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	ctx := context.Background()
	decline := func() {
		t.Helper()
		m.Declined(&Challenge{
			ID: m.challengeID, Speed: "blitz", Rated: true, DeclineReasonKey: "tooFast",
			Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
		})
		m.filters = map[filterKey]time.Time{}
	}

	*clock = clock.Add(2 * time.Minute)
	m.Tick(ctx, 0)
	for _, wait := range []time.Duration{2, 4, 8, 8} {
		decline()
		sent := f.count()
		*clock = clock.Add(wait*time.Minute - 10*time.Second)
		m.Tick(ctx, 0)
		if f.count() != sent {
			t.Fatalf("challenged before %v passed after %d misses", wait*time.Minute, m.misses)
		}
		*clock = clock.Add(20 * time.Second)
		m.Tick(ctx, 0)
		if f.count() != sent+1 {
			t.Fatalf("did not challenge %v after %d misses", wait*time.Minute, m.misses)
		}
	}

	m.Started(m.challengeID)
	m.GameDone(gameResult{})
	*clock = clock.Add(time.Minute + 10*time.Second)
	m.Tick(ctx, 0)
	if f.count() != 6 {
		t.Fatalf("got %d challenges, want the wait to reset to a minute after a game", f.count())
	}
}

func TestMatchmakingBacksOffWhenNoBotIsSuitable(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	m.cfg.OpponentMinRating, m.cfg.OpponentMaxRating, m.cfg.OpponentRatingDifference = 3000, 4000, nil
	ctx := context.Background()
	for range 180 {
		*clock = clock.Add(10 * time.Second)
		m.Tick(ctx, 0)
	}
	if f.count() != 0 || f.lookups != 5 {
		t.Fatalf("listed online bots %d times in 30 minutes with none suitable, want 5", f.lookups)
	}
}

func TestMatchmakingAsksForAllOnlineBots(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	*clock = clock.Add(2 * time.Minute)
	m.Tick(context.Background(), 0)
	if f.onlineNb != "512" {
		t.Fatalf("listed online bots with nb=%q, want 512", f.onlineNb)
	}
}

func TestMatchmakingPrefersBotsActiveAtTheSpeed(t *testing.T) {
	f := &fakeMatchServer{bots: []string{
		`{"id":"rusty","username":"Rusty","perfs":{"blitz":{"rating":1500,"games":15,"prov":true}}}`,
		`{"id":"good","username":"Good","perfs":{"blitz":{"rating":1550,"games":10}}}`,
	}}
	m, clock := newTestMatchmaker(t, f, "fine")
	ctx := context.Background()

	for i := range 5 {
		*clock = clock.Add(10 * time.Minute)
		m.Tick(ctx, 0)
		if f.count() != i+1 || f.targets[i] != "Good" {
			t.Fatalf("targets = %v, want only Good while it is ready", f.targets)
		}
		m.Started(m.challengeID)
	}

	m.Declined(&Challenge{
		ID: "old", Speed: "blitz", Rated: true, DeclineReasonKey: "timeControl",
		Challenger: &Player{ID: "testbot"}, DestUser: &Player{ID: "good", Name: "Good"},
	})
	*clock = clock.Add(10 * time.Minute)
	m.Tick(ctx, 0)
	if got := f.targets[len(f.targets)-1]; got != "Rusty" {
		t.Fatalf("challenged %s, want Rusty when no established bot is ready", got)
	}
}

func TestMatchmakingAvoidsBotsThatDoNotMove(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	path := filepath.Join(t.TempDir(), "history.json")
	m.history = loadHistory(path, slog.Default())
	ctx := context.Background()
	play := func(r gameResult) {
		t.Helper()
		sent := f.count()
		*clock = clock.Add(2 * time.Minute)
		m.Tick(ctx, 0)
		if f.count() != sent+1 {
			t.Fatal("did not challenge the bot")
		}
		r.id, r.opponent = m.challengeID, "Good"
		m.Started(r.id)
		m.GameDone(r)
	}
	avoidedFor := func(d time.Duration) {
		t.Helper()
		sent := f.count()
		*clock = clock.Add(d - time.Minute)
		m.Tick(ctx, 0)
		if f.count() != sent || !loadHistory(path, slog.Default()).avoided("Good", *clock) {
			t.Fatalf("bot was not avoided for %s", d)
		}
		*clock = clock.Add(time.Minute)
		if m.Avoids("Good") {
			t.Fatalf("bot was avoided for more than %s", d)
		}
	}

	play(gameResult{noShow: true})
	avoidedFor(24 * time.Hour)
	play(gameResult{noShow: true})
	avoidedFor(48 * time.Hour)
	play(gameResult{played: true})
	play(gameResult{noShow: true})
	avoidedFor(24 * time.Hour)
}
