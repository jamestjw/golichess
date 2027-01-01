package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeLichess struct {
	t        *testing.T
	opponent *Engine
	plies    int

	mu       sync.Mutex
	moves    []string
	declined map[string]string
	chats    []string
	ended    bool
	events   chan string
	updates  chan string
	finished chan struct{}
}

func (f *fakeLichess) state(status, winner string) string {
	b, _ := json.Marshal(map[string]any{
		"type": "gameState", "moves": strings.Join(f.moves, " "),
		"wtime": 60000, "btime": 60000, "winc": 1000, "binc": 1000,
		"status": status, "winner": winner,
	})
	return string(b)
}

func (f *fakeLichess) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/api/token/test":
		fmt.Fprint(w, `{"tok":{"scopes":"bot:play,challenge:write"}}`)
	case path == "/api/account":
		fmt.Fprint(w, `{"id":"testbot","username":"TestBot","title":"BOT","perfs":{"blitz":{"rating":1500}}}`)
	case path == "/api/account/playing":
		f.mu.Lock()
		ended := f.ended
		f.mu.Unlock()
		if ended {
			fmt.Fprint(w, `{"nowPlaying":[]}`)
		} else {
			fmt.Fprint(w, `{"nowPlaying":[{"gameId":"g1","speed":"blitz","opponent":{"id":"opp","username":"Opp"}}]}`)
		}
	case path == "/api/stream/event":
		f.stream(w, r, f.events)
	case path == "/api/challenge/g1/accept":
		f.events <- `{"type":"gameStart","game":{"gameId":"g1","id":"g1","speed":"blitz"}}`
		fmt.Fprint(w, `{"ok":true}`)
	case strings.HasSuffix(path, "/decline"):
		r.ParseForm()
		id := strings.Split(path, "/")[3]
		f.mu.Lock()
		f.declined[id] = r.Form.Get("reason")
		f.mu.Unlock()
		fmt.Fprint(w, `{"ok":true}`)
	case path == "/api/bot/game/stream/g1":
		f.mu.Lock()
		st := f.state("started", "")
		f.mu.Unlock()
		full := `{"type":"gameFull","id":"g1","rated":false,"speed":"blitz","variant":{"key":"standard"},` +
			`"perf":{"name":"Blitz"},"clock":{"initial":60000,"increment":1000},` +
			`"white":{"id":"testbot","name":"TestBot","title":"BOT","rating":1500},` +
			`"black":{"id":"opp","name":"Opp","rating":1400},"initialFen":"startpos","state":` + st + `}`
		ch := make(chan string, 1)
		ch <- full
		go func() {
			for u := range f.updates {
				ch <- u
			}
		}()
		f.stream(w, r, ch)
	case strings.HasPrefix(path, "/api/bot/game/g1/move/"):
		move := strings.TrimPrefix(path, "/api/bot/game/g1/move/")
		fmt.Fprint(w, `{"ok":true}`)
		go f.reply(move)
	case path == "/api/bot/game/g1/chat":
		r.ParseForm()
		f.mu.Lock()
		f.chats = append(f.chats, r.Form.Get("room")+": "+r.Form.Get("text"))
		f.mu.Unlock()
		fmt.Fprint(w, `{"ok":true}`)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, path)
		http.NotFound(w, r)
	}
}

func (f *fakeLichess) stream(w http.ResponseWriter, r *http.Request, ch <-chan string) {
	flusher := w.(http.Flusher)
	w.WriteHeader(200)
	flusher.Flush()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case line := <-ch:
			io.WriteString(w, line+"\n")
		case <-tick.C:
			io.WriteString(w, "\n")
		}
		flusher.Flush()
	}
}

func (f *fakeLichess) reply(move string) {
	f.mu.Lock()
	f.moves = append(f.moves, move)
	if len(f.moves) >= f.plies {
		f.ended = true
		st := f.state("resign", "white")
		f.mu.Unlock()
		f.updates <- st
		close(f.finished)
		return
	}
	moves := append([]string(nil), f.moves...)
	f.updates <- f.state("started", "")
	f.mu.Unlock()

	res, err := f.opponent.Search(context.Background(), "startpos", moves, "movetime 50")
	if err != nil {
		f.t.Errorf("opponent: %v", err)
		return
	}
	f.mu.Lock()
	f.moves = append(f.moves, res.BestMove)
	st := f.state("started", "")
	f.mu.Unlock()
	f.updates <- st
}

func TestPlaysGameAgainstFakeLichess(t *testing.T) {
	sf, err := exec.LookPath("stockfish")
	if err != nil {
		t.Skip("stockfish not installed")
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	opp, err := StartEngine(ctx, EngineConfig{Path: sf}, slog.With("who", "opponent"))
	if err != nil {
		t.Fatal(err)
	}
	defer opp.Quit()

	f := &fakeLichess{
		t: t, opponent: opp, plies: 12,
		declined: map[string]string{},
		events:   make(chan string, 10),
		updates:  make(chan string, 10),
		finished: make(chan struct{}),
	}
	f.events <- `{"type":"challenge","challenge":{"id":"c2","rated":false,"speed":"blitz","variant":{"key":"atomic"},` +
		`"perf":{"name":"Atomic"},"timeControl":{"type":"clock","limit":60,"increment":1},"challenger":{"id":"x","name":"X","rating":1500}}}`
	f.events <- `{"type":"challenge","challenge":{"id":"g1","rated":false,"speed":"blitz","variant":{"key":"standard"},` +
		`"perf":{"name":"Blitz"},"timeControl":{"type":"clock","limit":60,"increment":1},"challenger":{"id":"opp","name":"Opp","rating":1400}}}`
	srv := httptest.NewServer(f)
	defer srv.Close()

	cfg := defaultConfig()
	cfg.URL = srv.URL + "/"
	cfg.Token = "tok"
	cfg.MoveOverhead = 100
	cfg.Engine.Path = sf
	cfg.Engine.Ponder = true
	cfg.Engine.UCIOptions = map[string]any{"Threads": 1, "Hash": 16}
	cfg.Greeting.Goodbye = "Bye {opponent}, from {me}{junk}"
	cfg.Greeting.GoodbyeSpectators = "{recap}"

	li, _ := NewClient(cfg.URL, cfg.Token)
	if err := li.CheckToken(ctx); err != nil {
		t.Fatal(err)
	}
	profile, err := li.Profile(ctx)
	if err != nil {
		t.Fatal(err)
	}

	botCtx, stopBot := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		NewBot(&cfg, li, profile, nil, NewGameSlots(0)).Run(botCtx, ctx)
		close(done)
	}()

	select {
	case <-f.finished:
	case <-ctx.Done():
		t.Fatal("game did not finish")
	}
	time.Sleep(500 * time.Millisecond)
	stopBot()
	<-done

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.moves) < f.plies {
		t.Errorf("got %d plies, want at least %d: %v", len(f.moves), f.plies, f.moves)
	}
	if f.declined["c2"] != "standard" {
		t.Errorf("atomic challenge decline reason = %q", f.declined["c2"])
	}
	if len(f.chats) == 0 || !strings.HasPrefix(f.chats[0], "player: engine ") || !slices.Contains(f.chats, "player: Bye Opp, from TestBot") {
		t.Errorf("chats = %q", f.chats)
	}
	recapRe := regexp.MustCompile(`^spectator: (My eval (ranged from|stayed at)|I was winning from move) .*Median per move: \S+ nodes, depth \d+\.$`)
	if !slices.ContainsFunc(f.chats, recapRe.MatchString) {
		t.Errorf("no recap for the spectators in %q", f.chats)
	}
}
