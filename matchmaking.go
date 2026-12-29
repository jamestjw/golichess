package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

const (
	challengeExpiry      = 25 * time.Second
	minChallengeInterval = time.Minute
	maxMissDoublings     = 3
	maxWaitDuringGames   = 10 * time.Minute
	profileRefresh       = 5 * time.Minute
	minRateLimitBackoff  = 5 * time.Minute
	maxRateLimitBackoff  = time.Hour
)

type filterKey struct {
	user   string
	aspect string
}

type Matchmaker struct {
	log         *slog.Logger
	reserve     func() bool
	cfg         MatchmakingConfig
	concurrency int
	li          *Client
	profile     Profile
	now         func() time.Time
	rand        *rand.Rand

	challengeID      string
	challengeTo      string
	lastChallenge    time.Time
	lastGameEnded    time.Time
	lastProfile      time.Time
	rateLimitedUntil time.Time
	backoff          time.Duration
	misses           int
	filters          map[filterKey]time.Time
	history          *opponentHistory
}

func NewMatchmaker(cfg *Config, li *Client, profile Profile) *Matchmaker {
	m := &Matchmaker{
		log:         li.log,
		reserve:     func() bool { return true },
		cfg:         cfg.Matchmaking,
		concurrency: cfg.Challenge.Concurrency,
		li:          li,
		profile:     profile,
		now:         time.Now,
		rand:        rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0)),
		filters:     map[filterKey]time.Time{},
		history:     loadHistory(cfg.Matchmaking.HistoryFile, li.log),
	}
	start := m.now()
	m.lastChallenge = start
	m.lastGameEnded = start
	m.lastProfile = start
	blocked := slices.Clone(cfg.Matchmaking.BlockList)
	if cfg.Matchmaking.IncludeChallengeBlockList {
		blocked = append(blocked, cfg.Challenge.BlockList...)
	}
	m.neverChallenge(blocked...)
	if m.cfg.AllowMatchmaking {
		m.log.Info("matchmaking on", "first_challenge_after", m.nextChallengeTime().Format(time.TimeOnly), "bots_skipped_for_refusals", m.history.countSkipped(start))
	}
	return m
}

func (m *Matchmaker) neverChallenge(names ...string) {
	for _, name := range names {
		m.filters[filterKey{user: strings.ToLower(name)}] = m.now().Add(10 * 365 * 24 * time.Hour)
	}
}

func (m *Matchmaker) filtered(user, aspect string) bool {
	return m.now().Before(m.filters[filterKey{strings.ToLower(user), aspect}]) || m.history.filtered(user, aspect, m.now())
}

func (m *Matchmaker) addFilter(user, aspect string, d time.Duration, reason string) {
	until := m.now().Add(d)
	m.filters[filterKey{strings.ToLower(user), aspect}] = until
	args := []any{"opponent", user, "reason", reason, "until", until.Format(time.DateTime)}
	if aspect != "" {
		args = append(args, "only_for", aspect)
	}
	m.log.Info("not challenging bot", args...)
}

func (m *Matchmaker) nextChallengeTime() time.Time {
	t := m.lastGameEnded.Add(time.Duration(m.cfg.ChallengeTimeout) * time.Minute)
	if next := m.lastChallenge.Add(m.challengeInterval()); next.After(t) {
		t = next
	}
	if m.rateLimitedUntil.After(t) {
		t = m.rateLimitedUntil
	}
	return t
}

func (m *Matchmaker) challengeInterval() time.Duration {
	return minChallengeInterval << min(m.misses, maxMissDoublings)
}

func (m *Matchmaker) missed() {
	m.misses++
	m.log.Info("matchmaking found no game", "misses_in_a_row", m.misses, "next_challenge_after", m.nextChallengeTime().Format(time.TimeOnly))
}

func (m *Matchmaker) GameDone(r gameResult) {
	m.lastGameEnded = m.now()
	switch {
	case r.noShow:
		m.history.noShow(r.opponent, m.now())
	case r.played:
		m.history.played(r.opponent)
	}
}

func (m *Matchmaker) Avoids(name string) bool {
	return m.history.avoided(name, m.now())
}

func (m *Matchmaker) Started(gameID string) {
	m.misses = 0
	if m.challengeID == gameID {
		m.history.accepted(m.challengeTo)
		m.challengeID = ""
	}
}

func (m *Matchmaker) declineCanBeMet(reason string) bool {
	switch strings.ToLower(reason) {
	case "toofast", "tooslow", "timecontrol":
		return true
	case "rated":
		return m.cfg.ChallengeMode != "casual"
	case "casual":
		return m.cfg.ChallengeMode != "rated"
	}
	return false
}

func (m *Matchmaker) Declined(c *Challenge) {
	if c.DestUser == nil || !strings.EqualFold(c.challenger().ID, m.profile.ID) {
		return
	}
	opponent := c.DestUser.Name
	m.log.Info("challenge declined", "opponent", opponent, "reason", c.DeclineReasonKey)
	if m.challengeID == c.ID {
		m.challengeID = ""
		switch {
		case strings.EqualFold(c.DeclineReasonKey, "noBot"):
			m.history.block(opponent, "declined: does not play bots", m.now())
		case !m.declineCanBeMet(c.DeclineReasonKey):
			m.history.refused(opponent, "declined: "+c.DeclineReasonKey, m.now())
		}
		m.missed()
	}
	if m.cfg.ChallengeFilter == "none" {
		return
	}
	aspect := ""
	if m.cfg.ChallengeFilter == "fine" {
		switch strings.ToLower(c.DeclineReasonKey) {
		case "toofast", "tooslow", "timecontrol":
			aspect = c.Speed
		case "rated", "casual":
			aspect = c.mode()
		case "standard", "variant":
			aspect = "standard"
		}
	}
	m.history.declined(opponent, aspect, "declined: "+c.DeclineReasonKey, m.now())
}

// Tick creates a challenge when the bot has been idle long enough. busy is
// the number of running games plus accepted challenges and queued ones.
func (m *Matchmaker) Tick(ctx context.Context, busy int) {
	if !m.cfg.AllowMatchmaking {
		return
	}
	maxGames := min(1, m.concurrency)
	maxWait := time.Duration(1<<63 - 1)
	if m.cfg.AllowDuringGames {
		maxGames = m.concurrency
		maxWait = maxWaitDuringGames
	}
	now := m.now()
	expired := m.challengeID != "" && now.Sub(m.lastChallenge) >= challengeExpiry
	if expired {
		m.log.Info("cancelling unanswered challenge", "id", m.challengeID)
		if err := m.li.CancelChallenge(ctx, m.challengeID); err != nil {
			m.log.Debug("cancel failed", "id", m.challengeID, "err", err)
		}
		m.challengeID = ""
		m.history.refused(m.challengeTo, "unanswered", now)
		m.missed()
	}
	if busy >= maxGames || busy > 0 && now.Sub(m.lastChallenge) < maxWait {
		return
	}
	idle := !now.Before(m.lastGameEnded.Add(time.Duration(m.cfg.ChallengeTimeout)*time.Minute)) && !now.Before(m.rateLimitedUntil)
	if !(idle || expired) || now.Sub(m.lastChallenge) <= m.challengeInterval() {
		return
	}
	if m.reserve() {
		m.challenge(ctx)
	}
}

func (m *Matchmaker) Challenging() bool {
	return m.challengeID != ""
}

func gameCategory(base, increment int) string {
	switch d := base + 40*increment; {
	case d < 179:
		return "bullet"
	case d < 479:
		return "blitz"
	case d < 1499:
		return "rapid"
	}
	return "classical"
}

func (m *Matchmaker) refreshProfile(ctx context.Context) {
	if m.now().Sub(m.lastProfile) < profileRefresh {
		return
	}
	m.lastProfile = m.now()
	if p, err := m.li.Profile(ctx); err == nil {
		m.profile = *p
	}
}

func (m *Matchmaker) CurrentProfile(ctx context.Context) *Profile {
	m.refreshProfile(ctx)
	return &m.profile
}

func (m *Matchmaker) challenge(ctx context.Context) {
	m.lastChallenge = m.now()
	m.refreshProfile(ctx)

	bots, err := m.li.OnlineBots(ctx)
	if err != nil {
		m.log.Warn("could not list online bots", "err", err)
		return
	}
	modes := []bool{m.cfg.ChallengeMode == "rated"}
	if m.cfg.ChallengeMode == "random" {
		modes = []bool{true, false}
	}
	var options, established []matchOption
	clocks := 0
	for _, base := range m.cfg.ChallengeInitialTime {
		for _, inc := range m.cfg.ChallengeIncrement {
			if base == 0 && inc == 0 {
				continue
			}
			clocks++
			for _, rated := range modes {
				o := matchOption{base: base, inc: inc, rated: rated, speed: gameCategory(base, inc), mode: "casual"}
				if rated {
					o.mode = "rated"
				}
				o.lo, o.hi = m.ratingRange(o.speed)
				o.bots = m.suitable(bots, o.speed, o.mode, o.lo, o.hi)
				if len(o.bots) == 0 {
					continue
				}
				options = append(options, o)
				if o.bots = notProvisional(o.bots, o.speed); len(o.bots) > 0 {
					established = append(established, o)
				}
			}
		}
	}
	if clocks == 0 {
		m.log.Error("matchmaking has only a 0+0 clock; give challenge_initial_time or challenge_increment a value above 0")
		return
	}
	if len(options) == 0 {
		m.log.Info("no suitable bots online")
		m.missed()
		return
	}
	if len(established) > 0 {
		options = established
	}
	o := options[m.rand.IntN(len(options))]
	base, inc, rated, speed, mode := o.base, o.inc, o.rated, o.speed, o.mode
	m.log.Info("found bots to challenge", "speed", speed, "mode", mode, "min_rating", o.lo, "max_rating", o.hi, "bots", len(o.bots))

	opponent := m.pick(o.bots, speed, o.lo, o.hi)
	if blocking, err := m.li.IsBlocking(ctx, opponent.Username); err == nil && blocking {
		m.addFilter(opponent.Username, "", 10*365*24*time.Hour, "you block this bot on Lichess")
		return
	}

	m.log.Info("challenging", "opponent", opponent.Username, "rating", opponent.Perfs[speed].Rating, "clock", fmt.Sprintf("%d+%d", base, inc), "mode", mode)
	id, err := m.li.CreateChallenge(ctx, opponent.Username, rated, base, inc)
	if err == nil {
		m.challengeID = id
		m.challengeTo = opponent.Username
		m.backoff = 0
		return
	}
	m.log.Warn("could not create challenge", "opponent", opponent.Username, "err", err)
	var refused *ChallengeRefusedError
	var limited *RateLimitedError
	switch {
	case errors.As(err, &refused) && refused.DailyLimit() && refused.Status == 429:
		m.rateLimitedUntil = m.now().Add(refused.RateLimitWait)
		m.log.Warn("bot reached its daily limit of games against bots", "until", m.rateLimitedUntil.Format(time.DateTime))
	case errors.As(err, &refused) && refused.DailyLimit():
		wait := refused.RateLimitWait
		if wait <= 0 {
			wait = firstDeclineFilter
		}
		m.history.pause(opponent.Username, "it reached its daily limit of games against bots", m.now().Add(wait))
		m.missed()
	case errors.As(err, &refused) && refused.Status == 429:
		m.backoff = min(max(2*m.backoff, minRateLimitBackoff), maxRateLimitBackoff)
		m.rateLimitedUntil = m.now().Add(m.backoff)
		m.log.Warn("lichess is rate limiting challenges, pausing matchmaking", "until", m.rateLimitedUntil.Format(time.DateTime))
	case errors.As(err, &refused):
		m.history.declined(opponent.Username, "", fmt.Sprintf("challenge refused with HTTP %d", refused.Status), m.now())
		m.history.refused(opponent.Username, fmt.Sprintf("refused with HTTP %d", refused.Status), m.now())
		m.missed()
	case errors.As(err, &limited):
		m.rateLimitedUntil = m.now().Add(limited.Wait)
	}
}

type matchOption struct {
	base, inc   int
	rated       bool
	speed, mode string
	lo, hi      int
	bots        []OnlineBot
}

func notProvisional(bots []OnlineBot, speed string) []OnlineBot {
	var out []OnlineBot
	for _, b := range bots {
		if !b.Perfs[speed].Prov {
			out = append(out, b)
		}
	}
	return out
}

func (m *Matchmaker) suitable(bots []OnlineBot, speed, mode string, lo, hi int) []OnlineBot {
	var out []OnlineBot
	for _, b := range bots {
		perf := b.Perfs[speed]
		if strings.EqualFold(b.ID, m.profile.ID) || m.filtered(b.Username, "") || m.filtered(b.Username, speed) || m.filtered(b.Username, mode) || m.filtered(b.Username, "standard") ||
			m.history.skipped(b.Username, m.now()) || m.Avoids(b.Username) || perf.Games == 0 || perf.Rating < lo || perf.Rating > hi {
			continue
		}
		out = append(out, b)
	}
	return out
}

func (m *Matchmaker) ratingRange(speed string) (lo, hi int) {
	lo, hi = m.cfg.OpponentMinRating, m.cfg.OpponentMaxRating
	r := m.profile.Perfs[speed].Rating
	if r <= 0 {
		return lo, hi
	}
	if d := m.cfg.OpponentRatingDifference; d != nil {
		lo, hi = r-*d, r+*d
	}
	if b := m.cfg.OpponentRatingBelow; b != nil {
		lo = r - *b
	}
	if a := m.cfg.OpponentRatingAbove; a != nil {
		hi = r + *a
	}
	return lo, hi
}

func (m *Matchmaker) pick(bots []OnlineBot, speed string, lo, hi int) OnlineBot {
	weights := make([]int, len(bots))
	total := 0
	for i, b := range bots {
		r := b.Perfs[speed].Rating
		switch m.cfg.RatingPreference {
		case "high":
			weights[i] = r - min(lo-(hi-lo), lo-1)
		case "low":
			weights[i] = max(hi+(hi-lo), hi+1) - r
		default:
			weights[i] = 1
		}
		total += weights[i]
	}
	n := m.rand.IntN(total)
	for i, w := range weights {
		if n < w {
			return bots[i]
		}
		n -= w
	}
	return bots[len(bots)-1]
}
