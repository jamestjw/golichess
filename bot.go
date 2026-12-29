package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	eventStreamIdle   = 30 * time.Second
	pendingTTL        = time.Minute
	onlineCheckPeriod = time.Hour
)

type event struct {
	Type      string     `json:"type"`
	Challenge *Challenge `json:"challenge"`
	Game      *struct {
		ID     string `json:"id"`
		GameID string `json:"gameId"`
		Speed  string `json:"speed"`

		TournamentID string `json:"tournamentId"`
	} `json:"game"`
}

type Bot struct {
	log     *slog.Logger
	slots   *GameSlots
	waiting bool
	cfg     *Config
	li      *Client
	profile *Profile
	mm      *Matchmaker
	book    *OpeningBook

	mu      sync.Mutex
	queue   []*Challenge
	games   map[string]string
	pending map[string]time.Time

	now           func() time.Time
	arenas        *ArenaBoard
	arena         *Arena
	upcoming      []*Arena
	arenasChecked time.Time

	done chan gameResult
	wg   sync.WaitGroup
}

func NewBot(cfg *Config, li *Client, profile *Profile, book *OpeningBook, slots *GameSlots) *Bot {
	b := &Bot{
		log:     li.log,
		slots:   slots,
		book:    book,
		cfg:     cfg,
		li:      li,
		profile: profile,
		games:   map[string]string{},
		now:     time.Now,
		arenas:  NewArenaBoard(false),
		pending: map[string]time.Time{},
		done:    make(chan gameResult),
		mm:      NewMatchmaker(cfg, li, *profile),
	}
	b.mm.reserve = b.acquireSlot
	return b
}

func (b *Bot) acquireSlot() bool {
	if b.slots.Acquire(b.profile.ID) {
		return true
	}
	if !b.waiting {
		b.log.Debug("waiting for a game slot shared with the other accounts")
	}
	b.waiting = true
	return false
}

func (b *Bot) settleSlots() {
	b.mu.Lock()
	used := b.busy()
	b.mu.Unlock()
	if b.mm.Challenging() {
		used++
	}
	b.slots.Settle(b.profile.ID, used, b.waiting)
}

func (b *Bot) QueuedChallengers() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	names := make([]string, 0, len(b.queue))
	for _, c := range b.queue {
		names = append(names, c.challenger().Name)
	}
	return names
}

// Run handles lichess events until ctx is cancelled, then waits for the games
// to end. Games use gameCtx so they can outlive ctx.
func (b *Bot) Run(ctx, gameCtx context.Context) {
	events := make(chan event)
	reconnect := make(chan struct{}, 1)
	go b.watchEvents(ctx, events, reconnect)

	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	lastOnlineCheck := time.Now()
	b.joinTeams(ctx)
	wake := b.slots.Wake(b.profile.ID)

loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case ev := <-events:
			b.handleEvent(ctx, gameCtx, ev)
		case r := <-b.done:
			b.mu.Lock()
			delete(b.games, r.id)
			b.mu.Unlock()
			b.mm.GameDone(r)
			b.logSlots("freed", r.id)
		case <-wake:
		case <-tick.C:
			b.expirePending()
			if time.Since(lastOnlineCheck) > onlineCheckPeriod {
				lastOnlineCheck = time.Now()
				if online, err := b.li.IsOnline(ctx, b.profile.ID); err == nil && !online {
					b.log.Warn("lichess reports the bot offline, reconnecting event stream")
					select {
					case reconnect <- struct{}{}:
					default:
					}
				}
			}
		}
		b.settleSlots()
		b.waiting = false
		b.tickArena(ctx)
		b.acceptChallenges(ctx)
		b.mu.Lock()
		busy := b.busy() + len(b.queue)
		b.mu.Unlock()
		b.mm.Tick(ctx, busy)
		b.settleSlots()
	}
	b.leaveArena()

	b.mu.Lock()
	n := len(b.games)
	b.mu.Unlock()
	if n > 0 {
		if b.cfg.QuitAfterAllGamesFinish && gameCtx.Err() == nil {
			b.log.Info("waiting for games to finish; press Ctrl-C again to quit now", "games", n)
		}
		go func() {
			b.wg.Wait()
			close(b.done)
		}()
		for r := range b.done {
			b.mm.GameDone(r)
		}
	}
}

func (b *Bot) watchEvents(ctx context.Context, out chan<- event, reconnect <-chan struct{}) {
	backoff := time.Second
	for ctx.Err() == nil {
		sctx, cancel := context.WithCancel(ctx)
		lines, errc := b.li.streamLines(sctx, eventStreamIdle, epEventStream)
		connected := time.Now()
		b.log.Info("connected to event stream")
	read:
		for {
			select {
			case <-reconnect:
				cancel()
			case line, ok := <-lines:
				if !ok {
					break read
				}
				if len(line) == 0 {
					continue
				}
				var ev event
				if err := json.Unmarshal(line, &ev); err != nil {
					b.log.Warn("bad event", "line", string(line), "err", err)
					continue
				}
				select {
				case out <- ev:
				case <-ctx.Done():
				}
			}
		}
		cancel()
		err := <-errc
		if ctx.Err() != nil {
			return
		}
		if time.Since(connected) > time.Minute {
			backoff = time.Second
		}
		b.log.Warn("event stream closed, reconnecting", "err", err, "in", backoff)
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, time.Minute)
	}
}

func (b *Bot) handleEvent(ctx, gameCtx context.Context, ev event) {
	b.log.Debug("event", "type", ev.Type)
	switch ev.Type {
	case "challenge":
		if ev.Challenge != nil {
			b.handleChallenge(ctx, ev.Challenge)
		}
	case "challengeCanceled", "challengeDeclined":
		if ev.Challenge != nil {
			b.mu.Lock()
			delete(b.pending, ev.Challenge.ID)
			for i, c := range b.queue {
				if c.ID == ev.Challenge.ID {
					b.queue = append(b.queue[:i], b.queue[i+1:]...)
					break
				}
			}
			b.mu.Unlock()
			if ev.Type == "challengeDeclined" {
				b.mm.Declined(ev.Challenge)
			}
		}
	case "gameStart":
		if ev.Game != nil {
			id := ev.Game.GameID
			if id == "" {
				id = ev.Game.ID
			}
			b.mm.Started(id)
			b.startGame(gameCtx, id, ev.Game.Speed, ev.Game.TournamentID)
		}
	}
}

func (b *Bot) handleChallenge(ctx context.Context, c *Challenge) {
	if strings.EqualFold(c.challenger().ID, b.profile.ID) {
		return
	}
	b.log.Info("challenge received", "challenge", c.String())

	games := 0
	if b.cfg.Challenge.MaxSimultaneousGamesPerUser > 0 {
		ongoing, _ := b.li.OngoingGames(ctx)
		for _, g := range ongoing {
			if strings.EqualFold(g.Opponent.ID, c.challenger().ID) {
				games++
			}
		}
		b.mu.Lock()
		for _, q := range b.queue {
			if strings.EqualFold(q.challenger().ID, c.challenger().ID) {
				games++
			}
		}
		b.mu.Unlock()
	}

	profile := b.profile
	if below, above := b.cfg.Challenge.ratingRange(c.mode()); below != nil || above != nil {
		profile = b.mm.CurrentProfile(ctx)
	}
	reason := c.declineReason(b.cfg.Challenge, profile, games)
	if reason == "" && c.challenger().IsBot() && b.mm.Avoids(c.challenger().Name) {
		reason = "later"
	}
	if reason == "" && b.arena != nil && b.cfg.Challenge.Concurrency == 1 {
		reason = "later"
	}
	if reason != "" {
		b.log.Info("declining challenge", "id", c.ID, "reason", reason)
		if err := b.li.DeclineChallenge(ctx, c.ID, reason); err != nil {
			b.log.Warn("decline failed", "id", c.ID, "err", err)
		}
		return
	}
	b.mu.Lock()
	b.queue = append(b.queue, c)
	sortChallenges(b.queue, b.cfg.Challenge)
	b.mu.Unlock()
}

func (b *Bot) busy() int {
	n := len(b.games) + len(b.pending)
	if b.arena != nil && !slices.Contains(slices.Collect(maps.Values(b.games)), b.arena.ID) {
		n++
	}
	return n
}

func (b *Bot) acceptChallenges(ctx context.Context) {
	for ctx.Err() == nil {
		b.mu.Lock()
		if b.busy() >= b.cfg.Challenge.Concurrency || len(b.queue) == 0 {
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		if !b.acquireSlot() {
			return
		}
		b.mu.Lock()
		c := b.queue[0]
		b.queue = b.queue[1:]
		b.mu.Unlock()

		b.log.Info("accepting challenge", "challenge", c.String())
		err := b.li.AcceptChallenge(ctx, c.ID)
		switch {
		case err == nil:
			b.mu.Lock()
			b.pending[c.ID] = time.Now()
			b.mu.Unlock()
			b.logSlots("queued", c.ID)
		case isStatus(err, 404):
			b.log.Info("challenge no longer exists", "id", c.ID)
			b.settleSlots()
		default:
			b.log.Warn("accept failed", "id", c.ID, "err", err)
			b.settleSlots()
		}
	}
}

func (b *Bot) expirePending() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, at := range b.pending {
		if time.Since(at) > pendingTTL {
			b.log.Warn("accepted challenge never started", "id", id)
			delete(b.pending, id)
		}
	}
}

func (b *Bot) startGame(ctx context.Context, id, speed, tournament string) {
	b.mu.Lock()
	delete(b.pending, id)
	if _, ok := b.games[id]; ok {
		b.mu.Unlock()
		return
	}
	if speed == "correspondence" {
		b.mu.Unlock()
		b.log.Warn("correspondence games are not supported, ignoring", "game", id)
		return
	}
	b.games[id] = tournament
	b.mu.Unlock()
	b.logSlots("used", id)

	b.wg.Go(func() {
		b.done <- b.runGame(ctx, id)
	})
}

func (b *Bot) runGame(ctx context.Context, id string) gameResult {
	log := b.log.With("game", id)
	start := time.Now()
	backoff := time.Second
	for {
		result, err := b.playGame(ctx, id, log)
		if err == nil || ctx.Err() != nil {
			return result
		}
		log.Error("game error", "err", err)
		if time.Since(start) > 10*time.Minute || !b.li.IsGameOngoing(ctx, id) {
			return result
		}
		log.Info("retrying game", "in", backoff)
		if !sleepCtx(ctx, backoff) {
			return result
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (b *Bot) logSlots(change, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.log.Info("game slot "+change, "id", id, "busy", b.busy(), "max", b.cfg.Challenge.Concurrency)
}

var errExitGame = errors.New("left game")
