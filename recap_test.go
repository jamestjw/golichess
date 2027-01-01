package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func evalAt(ply int, score Score) evaluation {
	return evaluation{ply: ply, info: Info{Score: &score}}
}

func cpAt(ply, cp int) evaluation { return evalAt(ply, Score{CP: cp}) }

func mateAt(ply, mate int) evaluation { return evalAt(ply, Score{IsMate: true, Mate: mate}) }

func searched(e evaluation, nodes int64, depth int) evaluation {
	e.info.Nodes, e.info.Depth = nodes, depth
	return e
}

func TestRecap(t *testing.T) {
	const italian = "e2e4 e7e5 g1f3 b8c6 f1c4 f8c5 c2c3 g8f6"
	longGame := strings.Repeat("g1f3 g8f6 f3g1 f6g8 ", 59) + "b2b4 a7a5 h2h3 a5b4 a2a3 b4a3 c1b2 a3b2 h3h4 b2a1q"
	cases := []struct {
		name   string
		fen    string
		moves  string
		evals  []evaluation
		result string
		want   string
	}{
		{
			name: "no evals", moves: "e2e4 e7e5", result: "win", want: "",
		},
		{
			name: "aborted before both sides moved", moves: "e2e4", result: "aborted",
			evals: []evaluation{cpAt(0, 30)},
			want:  "",
		},
		{
			name: "win after a black blunder", moves: "e2e4 e7e5 d1h5 e8e7 h5e5", result: "win",
			evals: []evaluation{
				searched(cpAt(0, 30), 700_000_000, 34),
				searched(cpAt(2, 25), 499_000_000, 30),
				searched(mateAt(4, 1), 1_000_000, 12),
			},
			want: "I was winning from move 3 (#1). Biggest swing: +0.25 to #1 after 2...Ke7. Median per move: 499.0M nodes, depth 30.",
		},
		{
			name: "win after a white blunder", moves: "f2f3 e7e5 g2g4 d8h4", result: "win",
			evals: []evaluation{cpAt(1, 50), mateAt(3, 1)},
			want:  "I was winning from move 2 (#1). Biggest swing: +0.50 to #1 after 2.g4.",
		},
		{
			name: "loss", moves: "e2e4 e7e5 f1c4 b8c6 d1h5 g8f6 h5f7", result: "loss",
			evals: []evaluation{cpAt(1, -20), cpAt(3, -30), cpAt(5, -235)},
			want:  "I was losing from move 3 (-2.35). Biggest swing: -0.30 to -2.35 after 3.Qh5.",
		},
		{
			name: "loss to a forced mate", moves: "e2e4 e7e5 f1c4 b8c6 d1h5 g8f6 h5f7", result: "loss",
			evals: []evaluation{cpAt(1, -20), cpAt(3, -30), mateAt(5, -1)},
			want:  "I was losing from move 3 (#-1). Biggest swing: -0.30 to #-1 after 3.Qh5.",
		},
		{
			name: "win counts from the last time the score became decisive", moves: italian, result: "win",
			evals: []evaluation{cpAt(0, 250), cpAt(2, 100), cpAt(4, 200), cpAt(6, 300)},
			want:  "I was winning from move 3 (+2.00). Biggest swing: +2.50 to +1.00 after 1...e5.",
		},
		{
			name: "quiet draw", moves: italian, result: "draw",
			evals: []evaluation{cpAt(0, 40), cpAt(2, 30), cpAt(4, -20), cpAt(6, 0)},
			want:  "My eval ranged from -0.20 to +0.40.",
		},
		{
			name: "constant eval", moves: italian, result: "draw",
			evals: []evaluation{cpAt(0, 30), cpAt(2, 30)},
			want:  "My eval stayed at +0.30.",
		},
		{
			name: "draw from a winning eval", moves: italian, result: "draw",
			evals: []evaluation{cpAt(0, 300), cpAt(2, 310)},
			want:  "My eval ranged from +3.00 to +3.10.",
		},
		{
			name: "win from an even eval", moves: italian, result: "win",
			evals: []evaluation{cpAt(0, 10), cpAt(2, 199)},
			want:  "My eval ranged from +0.10 to +1.99. Biggest swing: +0.10 to +1.99 after 1...e5.",
		},
		{
			name: "loss from a winning eval", moves: italian, result: "loss",
			evals: []evaluation{cpAt(0, 250), cpAt(2, 260)},
			want:  "My eval ranged from +2.50 to +2.60.",
		},
		{
			name: "piece capture", moves: "e2e4 d7d5 e4d5 d8d5", result: "draw",
			evals: []evaluation{cpAt(2, 0), cpAt(4, 150)},
			want:  "My eval ranged from +0.00 to +1.50. Biggest swing: +0.00 to +1.50 after 2...Qxd5.",
		},
		{
			name: "short castling", moves: "e2e4 e7e5 g1f3 g8f6 f1c4 f8c5 e1g1", result: "draw",
			evals: []evaluation{cpAt(5, 0), cpAt(7, 150)},
			want:  "My eval ranged from +0.00 to +1.50. Biggest swing: +0.00 to +1.50 after 4.O-O.",
		},
		{
			name: "long castling", moves: "d2d4 d7d5 g1f3 b8c6 e2e3 c8f5 f1e2 d8d7 e1g1 e8c8", result: "draw",
			evals: []evaluation{cpAt(8, 0), cpAt(10, 150)},
			want:  "My eval ranged from +0.00 to +1.50. Biggest swing: +0.00 to +1.50 after 5...O-O-O.",
		},
		{
			name: "en passant", moves: "e2e4 a7a6 e4e5 d7d5 e5d6", result: "draw",
			evals: []evaluation{cpAt(3, 0), cpAt(5, 150)},
			want:  "My eval ranged from +0.00 to +1.50. Biggest swing: +0.00 to +1.50 after 3.exd6.",
		},
		{
			name: "promotion with a capture", moves: "a2a4 b7b5 a4b5 a7a6 b5a6 c8b7 a6b7 d7d6 b7a8q", result: "loss",
			evals: []evaluation{cpAt(7, -150), cpAt(9, -900)},
			want:  "I was losing from move 5 (-9.00). Biggest swing: -1.50 to -9.00 after 5.bxa8=Q.",
		},
		{
			name: "promotion from a custom position", fen: "4k3/8/P7/8/8/8/8/4K3 w - - 0 1", moves: "a6a7 e8d7 a7a8n", result: "draw",
			evals: []evaluation{cpAt(1, -900), cpAt(3, 0)},
			want:  "My eval ranged from -9.00 to +0.00. Biggest swing: -9.00 to +0.00 after 2.a8=N.",
		},
		{
			name: "moves that cannot be replayed", moves: "e2e4 e7e5 d4d5", result: "draw",
			evals: []evaluation{cpAt(1, 0), cpAt(3, 150)},
			want:  "My eval ranged from +0.00 to +1.50. Biggest swing: +0.00 to +1.50 after 2.d4d5.",
		},
		{
			name: "longest message", moves: longGame, result: "loss",
			evals: []evaluation{
				searched(cpAt(244, 12345), 999_000_000, 245),
				searched(cpAt(246, -12345), 900_000, 100),
			},
			want: "I was losing from move 124 (-123.45). Biggest swing: +123.45 to -123.45 after 123...bxa1=Q. Median per move: 999.0M nodes, depth 245.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := recap(c.fen, strings.Fields(c.moves), c.evals, c.result, true, maxChatLen)
			if got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
			if len(got) > maxChatLen {
				t.Errorf("%d characters, max %d", len(got), maxChatLen)
			}
		})
	}
}

func TestRecapStoryBlackBotUsesWhiteRelativeScores(t *testing.T) {
	evals := []evaluation{cpAt(0, -30), cpAt(2, -250)}
	got := recapStory(evals, "win", false)
	want := "I was winning from move 2 (-2.50)."
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestGoodbyeFitsTheChatLimit(t *testing.T) {
	g := &Game{
		isWhite: true,
		me:      Player{Name: "OxRequin"},
		opp:     Player{Name: "Opponent"},
		state:   GameState{Status: "mate", Winner: "white", Moves: "e2e4 e7e5 d1h5 e8e7 h5e5"},
	}
	const (
		story  = "I was winning from move 3 (+123456789.00)."
		swing  = "Biggest swing: -123456789.00 to +123456789.00 after 2...Ke7."
		search = "Median per move: 999.0M nodes, depth 245."
	)
	g.evals = []evaluation{
		searched(cpAt(2, -12345678900), 999_000_000, 245),
		searched(cpAt(4, 12345678900), 900_000, 245),
	}
	padding := strings.Repeat("x", maxChatLen-len(story)-1)
	cases := []struct{ template, want string }{
		{"{recap}", story + " " + swing},
		{"Good game, {opponent}! {recap}", "Good game, Opponent! " + story + " " + swing},
		{strings.Repeat("x", 50) + " {recap}", strings.Repeat("x", 50) + " " + story + " " + search},
		{padding + " {recap}", padding + " " + story},
		{strings.Repeat("x", 120) + "{recap}", strings.Repeat("x", 120)},
	}
	for _, c := range cases {
		got := g.expand(c.template)
		if got != c.want {
			t.Errorf("%q:\ngot  %q\nwant %q", c.template, got, c.want)
		}
		if len(got) > maxChatLen {
			t.Errorf("%q: %d characters, max %d", c.template, len(got), maxChatLen)
		}
	}
}

const scriptedEngine = `
while read -r line; do
	case "$line" in
	uci) echo uciok ;;
	isready) echo readyok ;;
	*"moves e2e4 e7e5") score=30 ;;
	*"moves e2e4 e7e5 d1h5 e8e7") score=900 ;;
	*"moves e2e4 e7e5 d1h5 b8c6") score=40 ;;
	go*)
		[ -n "$score" ] && echo "info depth 10 score cp $score nodes 1000"
		echo "bestmove a2a3" ;;
	quit) exit ;;
	esac
done`

func TestSpectatorGoodbye(t *testing.T) {
	const evaluated = "e2e4 e7e5"
	cases := []struct {
		name   string
		states []GameState
		want   []string
	}{
		{
			name:   "nothing to say without an evaluation",
			states: []GameState{{Status: "started"}, {Status: "aborted"}},
		},
		{
			name: "resignation right after a takeback",
			states: []GameState{
				{Status: "started", Moves: evaluated},
				{Status: "started", Moves: evaluated + " d1h5 e8e7"},
				{Status: "started", Moves: evaluated + " d1h5 e8e7 a2a3", Btakeback: true},
				{Status: "started", Moves: evaluated + " d1h5"},
				{Status: "resign", Moves: evaluated + " d1h5", Winner: "white"},
			},
			want: []string{"My eval stayed at +0.30. Median per move: 1.0K nodes, depth 10."},
		},
		{
			name: "another move after a takeback",
			states: []GameState{
				{Status: "started", Moves: evaluated},
				{Status: "started", Moves: evaluated + " d1h5 e8e7"},
				{Status: "started", Moves: evaluated + " d1h5 e8e7 a2a3", Btakeback: true},
				{Status: "started", Moves: evaluated + " d1h5"},
				{Status: "started", Moves: evaluated + " d1h5 b8c6"},
				{Status: "resign", Moves: evaluated + " d1h5 b8c6", Winner: "white"},
			},
			want: []string{"My eval ranged from +0.30 to +0.40. Median per move: 1.0K nodes, depth 10."},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var goodbyes []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.FormValue("room") == "spectator" && !strings.HasPrefix(r.FormValue("text"), "engine ") {
					goodbyes = append(goodbyes, r.FormValue("text"))
				}
				fmt.Fprint(w, `{"ok":true}`)
			}))
			defer srv.Close()
			cfg := defaultConfig()
			cfg.URL = srv.URL + "/"
			cfg.MaxTakebacksAccepted = 1
			cfg.Engine.Path, cfg.Engine.Args = "sh", []string{"-c", scriptedEngine}
			cfg.Greeting.GoodbyeSpectators = " {recap} "
			li, err := NewClient(cfg.URL, "tok")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			g := &Game{bot: NewBot(&cfg, li, &Profile{ID: "testbot"}, nil, NewGameSlots(0)), cfg: &cfg, li: li, log: slog.Default(), id: "g1"}
			defer func() { g.engine.Quit() }()
			full := GameFull{White: Player{ID: "testbot"}, InitialFen: "startpos"}
			full.Variant.Key = "standard"
			if err := g.setup(ctx, full); err != nil {
				t.Fatal(err)
			}
			for _, st := range c.states {
				if err := g.handleState(ctx, st); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(goodbyes, c.want) {
				t.Errorf("got  %q\nwant %q", goodbyes, c.want)
			}
		})
	}
}
