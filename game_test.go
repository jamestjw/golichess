package main

import (
	"fmt"
	"testing"
	"time"
)

func TestPonderClockCountsTheMoveJustPlayed(t *testing.T) {
	cfg := defaultConfig()
	cfg.MoveOverhead = 300
	for _, white := range []bool{true, false} {
		g := &Game{cfg: &cfg, isWhite: white}
		g.state = GameState{Wtime: 60000, Btime: 60000, Winc: 1000, Binc: 1000}
		received := time.Now().Add(-4 * time.Second)

		check := func(name, args string, want int64) {
			t.Helper()
			var wtime, btime, winc, binc int64
			if _, err := fmt.Sscanf(args, "wtime %d btime %d winc %d binc %d", &wtime, &btime, &winc, &binc); err != nil {
				t.Fatalf("%s: %q: %v", name, args, err)
			}
			own, other := wtime, btime
			if !white {
				own, other = btime, wtime
			}
			if own > want || own < want-1000 {
				t.Errorf("%s, white %v: own clock = %d, want about %d", name, white, own, want)
			}
			if other != 60000 || winc != 1000 || binc != 1000 {
				t.Errorf("%s, white %v: args = %q", name, white, args)
			}
		}
		check("go", g.goArgs(received, 10, 0), 55700)
		check("go ponder", g.ponderArgs(received, 10), 56700)
	}
}

func TestWhitePerspective(t *testing.T) {
	score := Score{CP: 1680}
	g := Game{isWhite: false}
	got := g.whitePerspective(Info{Score: &score})
	if got.Score.CP != -1680 {
		t.Fatalf("got %d centipawns, want -1680", got.Score.CP)
	}
	if score.CP != 1680 {
		t.Fatalf("input score was mutated: got %d centipawns", score.CP)
	}
}
