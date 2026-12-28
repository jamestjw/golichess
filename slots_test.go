package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestGameSlotsTakeTurns(t *testing.T) {
	s := NewGameSlots(1)
	wakeB := s.Wake("b")
	if !s.Acquire("a") || s.Acquire("b") || s.Acquire("a") {
		t.Fatal("only the first request should get the slot")
	}
	s.Settle("b", 0, true)
	s.Settle("a", 0, true)
	select {
	case <-wakeB:
	default:
		t.Fatal("b was not woken")
	}
	if s.Acquire("a") {
		t.Fatal("a got the slot ahead of b")
	}
	s.Settle("b", 0, false)
	if !s.Acquire("a") {
		t.Fatal("a did not get the slot after b left the line")
	}
}

func TestGameSlotsCountGamesAboveTheLimit(t *testing.T) {
	s := NewGameSlots(2)
	s.Settle("a", 3, false)
	if s.Acquire("b") {
		t.Fatal("got a slot above the limit")
	}
	s.Settle("a", 1, false)
	if !s.Acquire("b") {
		t.Fatal("no slot after games ended")
	}
}

func TestMatchmakingNeedsAGameSlot(t *testing.T) {
	f := &fakeMatchServer{}
	m, clock := newTestMatchmaker(t, f, "none")
	free := false
	m.reserve = func() bool { return free }
	*clock = clock.Add(24 * time.Hour)
	m.Tick(context.Background(), 0)
	if f.count() != 0 {
		t.Fatal("challenged without a slot")
	}
	free = true
	m.Tick(context.Background(), 0)
	if f.count() != 1 || !m.Challenging() {
		t.Fatal("did not challenge with a slot")
	}
}

type fakeAccounts struct {
	mu        sync.Mutex
	events    map[string]chan string
	active    int
	maxActive int
	order     []string
	finished  chan struct{}
	total     int
}

func (f *fakeAccounts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	account := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(r.URL.Path, "/")
	flush := func(line string) {
		io.WriteString(w, line+"\n")
		w.(http.Flusher).Flush()
	}
	switch {
	case r.URL.Path == "/api/stream/event":
		flush("")
		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-f.events[account]:
				flush(ev)
			}
		}
	case strings.HasSuffix(r.URL.Path, "/accept"):
		f.mu.Lock()
		f.active++
		f.maxActive = max(f.maxActive, f.active)
		f.order = append(f.order, account)
		f.mu.Unlock()
		f.events[account] <- fmt.Sprintf(`{"type":"gameStart","game":{"gameId":%q,"speed":"blitz"}}`, parts[3])
		fmt.Fprint(w, `{"ok":true}`)
	case strings.HasPrefix(r.URL.Path, "/api/bot/game/stream/"):
		time.Sleep(50 * time.Millisecond)
		f.mu.Lock()
		f.active--
		f.total--
		if f.total == 0 {
			close(f.finished)
		}
		f.mu.Unlock()
		flush(`{"type":"gameFull","variant":{"key":"atomic"},"state":{"status":"started"}}`)
	default:
		http.NotFound(w, r)
	}
}

func TestAccountsShareTheGameLimit(t *testing.T) {
	f := &fakeAccounts{events: map[string]chan string{}, finished: make(chan struct{}), total: 8}
	accounts := []string{"one", "two"}
	for _, a := range accounts {
		f.events[a] = make(chan string, 20)
		for i := range 4 {
			f.events[a] <- fmt.Sprintf(`{"type":"challenge","challenge":{"id":"%s%d","speed":"blitz","variant":{"key":"standard"},`+
				`"timeControl":{"type":"clock","limit":60,"increment":1},"challenger":{"id":"opp","name":"Opp","rating":1400}}}`, a, i)
		}
	}
	srv := httptest.NewServer(f)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	slots := NewGameSlots(1)
	var wg sync.WaitGroup
	for _, a := range accounts {
		cfg := defaultConfig()
		cfg.URL = srv.URL + "/"
		cfg.Challenge.Concurrency = 3
		cfg.Challenge.MaxSimultaneousGamesPerUser = 0
		li, err := NewClient(cfg.URL, a)
		if err != nil {
			t.Fatal(err)
		}
		bot := NewBot(&cfg, li, &Profile{ID: a}, nil, slots)
		wg.Go(func() { bot.Run(ctx, ctx) })
	}
	select {
	case <-f.finished:
	case <-time.After(5 * time.Second):
		t.Error("games did not all finish")
	}
	cancel()
	wg.Wait()

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.maxActive != 1 {
		t.Errorf("%d games at the same time, want 1", f.maxActive)
	}
	if len(f.order) == 8 && (f.order[6] == f.order[7] || f.order[4] == f.order[5]) {
		t.Errorf("accounts did not take turns: %v", f.order)
	}
}
