package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeArenaServer struct {
	mu       sync.Mutex
	start    time.Time
	posts    []string
	declined int
}

func (f *fakeArenaServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	arena := func(id string, limit int, startsAt string) string {
		return fmt.Sprintf(`{"id":%q,"fullName":%q,"rated":true,"minutes":60,"clock":{"limit":%d,"increment":0},"variant":{"key":"standard"},"startsAt":%s}`, id, id, limit, startsAt)
	}
	millis := fmt.Sprint(f.start.UnixMilli())
	switch {
	case r.URL.Path == "/api/team/bots/arena" && r.URL.Query().Get("status") == "created":
		fmt.Fprintln(w, arena("toolong", 20000, millis))
		fmt.Fprintln(w, arena("blitz", 180, millis))
	case r.URL.Path == "/api/team/bots/arena":
	case strings.HasPrefix(r.URL.Path, "/api/tournament/") && r.Method == http.MethodGet:
		body := arena("blitz", 180, `"2026-01-01T12:00:00Z"`)
		fmt.Fprint(w, strings.TrimSuffix(body, "}")+`,"botsAllowed":true,"verdicts":{"accepted":true}}`)
	case strings.HasSuffix(r.URL.Path, "/decline"):
		f.declined++
	case r.Method == http.MethodPost:
		f.posts = append(f.posts, r.URL.Path)
	default:
		http.NotFound(w, r)
	}
}

func newTestArenaBot(t *testing.T, url, id string, board *ArenaBoard, clock *time.Time) *Bot {
	cfg := defaultConfig()
	cfg.Tournaments.Teams = []string{"bots"}
	li, err := NewClient(url+"/", "tok")
	if err != nil {
		t.Fatal(err)
	}
	b := NewBot(&cfg, li, &Profile{ID: id, Username: id}, nil, NewGameSlots(0))
	b.now = func() time.Time { return *clock }
	b.arenas = board
	board.Register(id)
	return b
}

func TestBotEntersTeamArena(t *testing.T) {
	clock := time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)
	f := &fakeArenaServer{start: clock.Add(time.Hour)}
	srv := httptest.NewServer(f)
	defer srv.Close()
	board := NewArenaBoard(false)
	one := newTestArenaBot(t, srv.URL, "one", board, &clock)
	two := newTestArenaBot(t, srv.URL, "two", board, &clock)
	ctx := context.Background()
	tick := func() {
		one.tickArena(ctx)
		two.tickArena(ctx)
	}

	tick()
	if len(f.posts) != 0 {
		t.Fatalf("posts an hour before the start = %v", f.posts)
	}
	clock = f.start.Add(-arenaJoinLead)
	tick()
	clock = f.start
	tick()
	if !slices.Equal(f.posts, []string{"/api/tournament/blitz/join"}) {
		t.Fatalf("posts = %v, want one account to join the blitz arena", f.posts)
	}
	if one.busy() != 1 || two.busy() != 0 {
		t.Fatalf("busy = %d and %d, want the arena to use one game of the first account", one.busy(), two.busy())
	}
	one.games["g"] = "blitz"
	if one.busy() != 1 {
		t.Fatalf("busy = %d during an arena game, want 1", one.busy())
	}
	delete(one.games, "g")

	limit, increment := 180, 0
	c := &Challenge{ID: "c", Speed: "blitz", Challenger: &Player{ID: "x", Name: "X"}}
	c.Variant.Key = "standard"
	c.TimeControl.Type, c.TimeControl.Limit, c.TimeControl.Increment = "clock", &limit, &increment
	one.handleChallenge(ctx, c)
	if f.declined != 1 {
		t.Fatal("accepted a challenge during a tournament with concurrency 1")
	}

	one.leaveArena()
	if f.posts[len(f.posts)-1] != "/api/tournament/blitz/withdraw" {
		t.Fatalf("posts = %v, want a withdrawal", f.posts)
	}
	clock = f.start.Add(time.Hour)
	tick()
	if one.busy() != 0 || two.busy() != 0 {
		t.Fatal("arena still uses a game after it finished")
	}
}
