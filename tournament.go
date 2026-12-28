package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	arenaCheckPeriod = 5 * time.Minute
	arenaJoinLead    = 5 * time.Minute
	arenaTurnDelay   = time.Minute
)

type Arena struct {
	ID          string `json:"id"`
	FullName    string `json:"fullName"`
	Rated       bool   `json:"rated"`
	BotsAllowed bool   `json:"botsAllowed"`
	Clock       struct {
		Limit     int `json:"limit"`
		Increment int `json:"increment"`
	} `json:"clock"`
	Variant struct {
		Key string `json:"key"`
	} `json:"variant"`
	Verdicts struct {
		Accepted bool `json:"accepted"`
	} `json:"verdicts"`
	StartsAtMillis int64 `json:"startsAt"`
	Minutes        int   `json:"minutes"`
}

func (a *Arena) startsAt() time.Time {
	return time.UnixMilli(a.StartsAtMillis)
}

func (a *Arena) finishesAt() time.Time {
	return a.startsAt().Add(time.Duration(a.Minutes) * time.Minute)
}

// ArenaBoard keeps accounts that must not play each other out of the same
// arena, because Lichess can pair any two players of an arena.
type ArenaBoard struct {
	mu       sync.Mutex
	shared   bool
	accounts []string
	claims   map[string]string
}

func NewArenaBoard(shared bool) *ArenaBoard {
	return &ArenaBoard{shared: shared, claims: map[string]string{}}
}

func (b *ArenaBoard) Register(account string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.accounts = append(b.accounts, account)
}

func (b *ArenaBoard) Turn(account string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.shared {
		return 0
	}
	return time.Duration(max(0, slices.Index(b.accounts, account))) * arenaTurnDelay
}

func (b *ArenaBoard) Claim(arena, account string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.shared {
		return true
	}
	if holder, ok := b.claims[arena]; ok && holder != account {
		return false
	}
	b.claims[arena] = account
	return true
}

func (b *ArenaBoard) Entered(account string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i := slices.Index(b.accounts, account); i >= 0 {
		b.accounts = append(slices.Delete(b.accounts, i, i+1), account)
	}
}

func (b *ArenaBoard) Release(arena, account string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.claims[arena] == account {
		delete(b.claims, arena)
	}
}

func (b *Bot) joinTeams(ctx context.Context) {
	for _, team := range b.cfg.Tournaments.Teams {
		if err := b.li.JoinTeam(ctx, team); err != nil {
			b.log.Warn("could not join team; join it on Lichess by hand", "team", team, "err", err)
		}
	}
}

func (b *Bot) tickArena(ctx context.Context) {
	if len(b.cfg.Tournaments.Teams) == 0 {
		return
	}
	now := b.now()
	if a := b.arena; a != nil {
		if now.Before(a.finishesAt()) {
			return
		}
		b.log.Info("tournament finished", "tournament", a.FullName)
		b.arenas.Release(a.ID, b.profile.ID)
		b.setArena(nil)
	}
	if now.Sub(b.arenasChecked) >= arenaCheckPeriod {
		b.arenasChecked = now
		b.upcoming = b.findArenas(ctx)
	}
	for _, a := range b.upcoming {
		if now.Before(a.startsAt().Add(b.arenas.Turn(b.profile.ID)-arenaJoinLead)) || !now.Before(a.finishesAt()) {
			continue
		}
		if b.enterArena(ctx, a) {
			return
		}
	}
}

func (b *Bot) enterArena(ctx context.Context, a *Arena) bool {
	b.mu.Lock()
	full := b.busy() >= b.cfg.Challenge.Concurrency
	b.mu.Unlock()
	if full || b.mm.Challenging() || !b.arenas.Claim(a.ID, b.profile.ID) {
		return false
	}
	if !b.acquireSlot() {
		b.arenas.Release(a.ID, b.profile.ID)
		return false
	}
	if err := b.li.JoinArena(ctx, a.ID); err != nil {
		b.log.Warn("could not join tournament", "tournament", a.FullName, "err", err)
		b.arenas.Release(a.ID, b.profile.ID)
		b.upcoming = slices.DeleteFunc(slices.Clone(b.upcoming), func(u *Arena) bool { return u == a })
		b.settleSlots()
		return false
	}
	b.log.Info("joined tournament", "tournament", a.FullName, "url", b.cfg.URL+"tournament/"+a.ID, "starts", a.startsAt().Format(time.DateTime))
	b.setArena(a)
	b.arenas.Entered(b.profile.ID)
	b.settleSlots()
	return true
}

func (b *Bot) setArena(a *Arena) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.arena = a
}

func (b *Bot) leaveArena() {
	if b.arena == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.li.WithdrawArena(ctx, b.arena.ID); err != nil {
		b.log.Warn("could not leave tournament", "tournament", b.arena.FullName, "err", err)
	}
}

func (b *Bot) findArenas(ctx context.Context) []*Arena {
	var found []*Arena
	for _, team := range b.cfg.Tournaments.Teams {
		for _, status := range []string{"started", "created"} {
			arenas, err := b.li.TeamArenas(ctx, team, status)
			if err != nil {
				b.log.Warn("could not list tournaments", "team", team, "err", err)
				continue
			}
			for _, a := range arenas {
				now := b.now()
				if a.startsAt().After(now.Add(arenaCheckPeriod+arenaJoinLead)) || a.finishesAt().Before(now.Add(arenaJoinLead)) || !b.playsArena(a) {
					continue
				}
				detail, err := b.li.Arena(ctx, a.ID)
				if err != nil {
					b.log.Warn("could not get tournament", "tournament", a.FullName, "err", err)
					continue
				}
				if !detail.BotsAllowed || !detail.Verdicts.Accepted {
					b.log.Info("cannot enter tournament", "tournament", a.FullName, "bots_allowed", detail.BotsAllowed, "conditions_met", detail.Verdicts.Accepted)
					continue
				}
				found = append(found, a)
			}
		}
	}
	slices.SortFunc(found, func(x, y *Arena) int { return x.startsAt().Compare(y.startsAt()) })
	return found
}

func (b *Bot) playsArena(a *Arena) bool {
	mode := "casual"
	if a.Rated {
		mode = "rated"
	}
	limit, increment := a.Clock.Limit, a.Clock.Increment
	c := &Challenge{Speed: gameCategory(limit, increment), Challenger: &Player{Title: "BOT"}}
	c.TimeControl.Type, c.TimeControl.Limit, c.TimeControl.Increment = "clock", &limit, &increment
	return strings.EqualFold(a.Variant.Key, "standard") && slices.Contains(b.cfg.Challenge.Modes, mode) && c.supportedTimeControl(b.cfg.Challenge)
}

func (t *TournamentConfig) validate() []error {
	var errs []error
	for _, team := range t.Teams {
		if team == "" || strings.ContainsAny(team, "/ ") {
			errs = append(errs, fmt.Errorf("tournaments.teams: %q is not a team ID; use the last part of the team's URL", team))
		}
	}
	return errs
}
