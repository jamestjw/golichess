package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRatingDifferenceUsesTheCurrentRating(t *testing.T) {
	declined := map[string]bool{}
	lookups, fail := 0, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/account" && fail:
			lookups++
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/api/account":
			lookups++
			fmt.Fprint(w, `{"id":"testbot","username":"TestBot","perfs":{"blitz":{"rating":2000}}}`)
		case strings.HasSuffix(r.URL.Path, "/decline"):
			declined[strings.Split(r.URL.Path, "/")[3]] = true
			fmt.Fprint(w, `{"ok":true}`)
		}
	}))
	defer srv.Close()

	difference := 100
	cfg := defaultConfig()
	cfg.URL = srv.URL + "/"
	cfg.Challenge.MaxSimultaneousGamesPerUser = 0
	cfg.Challenge.RatingDifference = &difference
	li, err := NewClient(cfg.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	profile := &Profile{ID: "testbot", Perfs: map[string]Perf{"blitz": {Rating: 1500}}}
	b := NewBot(&cfg, li, profile, nil, NewGameSlots(0))
	clock := time.Now()
	b.mm.now = func() time.Time { return clock }

	receive := func(id string, rating int) {
		limit, inc := 180, 2
		c := &Challenge{ID: id, Rated: true, Speed: "blitz", Challenger: &Player{ID: "opp", Name: "Opp", Rating: rating}}
		c.Variant.Key, c.Perf.Name = "standard", "Blitz"
		c.TimeControl.Type, c.TimeControl.Limit, c.TimeControl.Increment = "clock", &limit, &inc
		b.handleChallenge(context.Background(), c)
	}

	receive("startup", 1500)
	if declined["startup"] || lookups != 0 {
		t.Fatalf("declined = %v, lookups = %d", declined, lookups)
	}
	clock = clock.Add(profileRefresh)
	receive("old", 1500)
	receive("current", 2000)
	if !declined["old"] || declined["current"] || lookups != 1 {
		t.Fatalf("declined = %v, lookups = %d", declined, lookups)
	}
	fail = true
	clock = clock.Add(profileRefresh)
	receive("offline", 2000)
	if declined["offline"] || lookups != 2 {
		t.Fatalf("declined = %v, lookups = %d", declined, lookups)
	}
}

func TestChallengeRatingRange(t *testing.T) {
	points := func(n int) *int { return &n }
	me := &Profile{Perfs: map[string]Perf{"blitz": {Rating: 2000}}}
	for name, tc := range map[string]struct {
		set    func(*ChallengeConfig)
		rated  bool
		lo, hi int
	}{
		"no range":                {func(c *ChallengeConfig) {}, true, 1, 4000},
		"below and above":         {func(c *ChallengeConfig) { c.RatingBelow, c.RatingAbove = points(300), points(800) }, true, 1700, 2800},
		"casual is not limited":   {func(c *ChallengeConfig) { c.RatingBelow, c.RatingAbove = points(300), points(800) }, false, 1, 4000},
		"only below":              {func(c *ChallengeConfig) { c.RatingBelow = points(300) }, true, 1700, 4000},
		"below beats difference":  {func(c *ChallengeConfig) { c.RatingBelow, c.RatingDifference = points(0), points(100) }, true, 2000, 2100},
		"max_rating still counts": {func(c *ChallengeConfig) { c.RatingAbove, c.MaxRating = points(800), 2500 }, true, 1, 2500},
		"casual included": {func(c *ChallengeConfig) {
			c.RatingDifference, c.RatingRangeModes = points(100), []string{"casual", "rated"}
		}, false, 1900, 2100},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := defaultConfig().Challenge
			tc.set(&cfg)
			for rating, want := range map[int]bool{tc.lo - 1: tc.lo == 1, tc.lo: true, tc.hi: true, tc.hi + 1: false} {
				c := &Challenge{Rated: tc.rated, Challenger: &Player{Rating: rating}}
				c.Perf.Name = "Blitz"
				if got := c.supportedRating(cfg, me); got != want {
					t.Errorf("rating %d supported = %v, want %v", rating, got, want)
				}
			}
		})
	}
}
