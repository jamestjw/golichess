package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGameResult(t *testing.T) {
	bot := Player{Name: "Opp", Title: "BOT"}
	tests := []struct {
		name    string
		isWhite bool
		opp     Player
		moves   string
		status  string
		aborted bool
		noShow  bool
		played  bool
	}{
		{name: "black never answers", isWhite: true, opp: bot, moves: "e2e4", status: "started", aborted: true, noShow: true},
		{name: "white never moves", opp: bot, status: "started", aborted: true, noShow: true},
		{name: "opponent aborts", opp: bot, status: "aborted", noShow: true},
		{name: "we never move", isWhite: true, opp: bot, status: "started", aborted: true},
		{name: "we never answer", opp: bot, moves: "e2e4", status: "aborted"},
		{name: "human", isWhite: true, opp: Player{Name: "Opp"}, moves: "e2e4", status: "aborted"},
		{name: "abort failed", isWhite: true, opp: bot, moves: "e2e4", status: "started"},
		{name: "played", isWhite: true, opp: bot, moves: "e2e4 e7e5", status: "resign", played: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &Game{isWhite: tt.isWhite, opp: tt.opp, aborted: tt.aborted, full: GameFull{InitialFen: "startpos"}, state: GameState{Moves: tt.moves, Status: tt.status}}
			if r := g.result(); r.noShow != tt.noShow || r.played != tt.played {
				t.Fatalf("result = %+v", r)
			}
		})
	}
}

func TestAbortsAndAvoidsBotThatNeverMoves(t *testing.T) {
	aborted := false
	declined := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/abort"):
			aborted = true
		case strings.HasSuffix(r.URL.Path, "/decline"):
			r.ParseForm()
			declined = r.Form.Get("reason")
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()
	cfg := defaultConfig()
	cfg.URL = srv.URL + "/"
	cfg.Challenge.MaxSimultaneousGamesPerUser = 0
	li, err := NewClient(cfg.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	b := NewBot(&cfg, li, &Profile{ID: "testbot"}, nil, NewGameSlots(0))
	ctx := context.Background()
	opp := Player{ID: "opp", Name: "Opp", Title: "BOT"}
	g := &Game{
		bot: b, cfg: &cfg, li: li, log: slog.Default(), id: "g1", isWhite: true, opp: opp,
		full: GameFull{InitialFen: "startpos"}, state: GameState{Moves: "e2e4", Status: "started"},
		abortAt: time.Now().Add(-time.Second),
	}
	if !g.shouldLeave(ctx) || !aborted {
		t.Fatal("game was not aborted")
	}
	b.mm.GameDone(g.result())

	limit, inc := 180, 2
	c := &Challenge{ID: "c1", Speed: "blitz", Challenger: &opp}
	c.Variant.Key = "standard"
	c.TimeControl.Type, c.TimeControl.Limit, c.TimeControl.Increment = "clock", &limit, &inc
	b.handleChallenge(ctx, c)
	if declined != "later" || len(b.queue) != 0 {
		t.Fatalf("declined = %q, queue = %v", declined, b.queue)
	}
}
