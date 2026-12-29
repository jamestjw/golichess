package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

type Player struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Title       string `json:"title"`
	Rating      int    `json:"rating"`
	Provisional bool   `json:"provisional"`
	AILevel     int    `json:"aiLevel"`
}

func (p Player) IsBot() bool {
	return p.Title == "BOT" || p.AILevel > 0
}

func (p Player) DisplayName() string {
	if p.AILevel > 0 {
		return fmt.Sprintf("AI level %d", p.AILevel)
	}
	return p.Name
}

func (p Player) String() string {
	if p.AILevel > 0 {
		return p.DisplayName()
	}
	rating := fmt.Sprint(p.Rating)
	if p.Provisional {
		rating += "?"
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s (%s)", p.Title, p.Name, rating))
}

type Challenge struct {
	ID      string `json:"id"`
	Rated   bool   `json:"rated"`
	Speed   string `json:"speed"`
	Variant struct {
		Key string `json:"key"`
	} `json:"variant"`
	Perf struct {
		Name string `json:"name"`
	} `json:"perf"`
	TimeControl struct {
		Type        string `json:"type"`
		Limit       *int   `json:"limit"`
		Increment   *int   `json:"increment"`
		DaysPerTurn *int   `json:"daysPerTurn"`
	} `json:"timeControl"`
	Challenger       *Player `json:"challenger"`
	DestUser         *Player `json:"destUser"`
	DeclineReasonKey string  `json:"declineReasonKey"`
}

func (c *Challenge) challenger() Player {
	if c.Challenger == nil {
		return Player{}
	}
	return *c.Challenger
}

func (c *Challenge) mode() string {
	if c.Rated {
		return "rated"
	}
	return "casual"
}

func (c *Challenge) String() string {
	return fmt.Sprintf("%s %s challenge from %s (%s)", c.Perf.Name, c.mode(), c.challenger(), c.ID)
}

func (c *Challenge) Score() int {
	ch := c.challenger()
	score := ch.Rating
	if c.Rated {
		score += 200
	}
	if ch.Title != "" && !ch.IsBot() {
		score += 200
	}
	return score
}

func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, s) })
}

// declineReason returns the lichess decline reason, or "" to accept.
func (c *Challenge) declineReason(cfg ChallengeConfig, me *Profile, gamesWithChallenger int) string {
	ch := c.challenger()
	switch {
	case ch.IsBot() && !cfg.AcceptBot:
		return "noBot"
	case !ch.IsBot() && cfg.OnlyBot:
		return "onlyBot"
	case c.Variant.Key != "standard":
		return "standard"
	case !c.supportedTimeControl(cfg):
		return "timeControl"
	case !slices.Contains(cfg.Modes, c.mode()):
		if c.Rated {
			return "casual"
		}
		return "rated"
	case !c.supportedRating(cfg, me):
		return "generic"
	case containsFold(cfg.BlockList, ch.Name):
		return "generic"
	case len(cfg.AllowList) > 0 && !containsFold(cfg.AllowList, ch.Name):
		return "generic"
	case cfg.MaxSimultaneousGamesPerUser > 0 && gamesWithChallenger >= cfg.MaxSimultaneousGamesPerUser:
		return "later"
	}
	return ""
}

func (c *Challenge) supportedTimeControl(cfg ChallengeConfig) bool {
	tc := c.TimeControl
	if tc.Type != "clock" || tc.Limit == nil || tc.Increment == nil {
		return false
	}
	if !slices.Contains(cfg.TimeControls, c.Speed) {
		return false
	}
	minInc := cfg.MinIncrement
	if cfg.BulletRequiresIncrement && c.Speed == "bullet" && c.challenger().IsBot() {
		minInc = max(minInc, 1)
	}
	return minInc <= *tc.Increment && *tc.Increment <= cfg.MaxIncrement &&
		cfg.MinBase <= *tc.Limit && *tc.Limit <= cfg.MaxBase
}

func (c *Challenge) supportedRating(cfg ChallengeConfig, me *Profile) bool {
	ch := c.challenger()
	if ch.Rating == 0 {
		return true
	}
	lo, hi := cfg.MinRating, cfg.MaxRating
	if below, above := cfg.ratingRange(c.mode()); below != nil || above != nil {
		if perf, ok := me.Perfs[strings.ToLower(c.Perf.Name)]; ok && perf.Rating > 0 {
			if below != nil {
				lo = max(lo, perf.Rating-*below)
			}
			if above != nil {
				hi = min(hi, perf.Rating+*above)
			}
		}
	}
	return lo <= ch.Rating && ch.Rating <= hi
}

func (cfg ChallengeConfig) ratingRange(mode string) (below, above *int) {
	if !slices.Contains(cfg.RatingRangeModes, mode) {
		return nil, nil
	}
	return cmp.Or(cfg.RatingBelow, cfg.RatingDifference), cmp.Or(cfg.RatingAbove, cfg.RatingDifference)
}

func sortChallenges(queue []*Challenge, cfg ChallengeConfig) {
	if cfg.SortBy == "best" {
		slices.SortStableFunc(queue, func(a, b *Challenge) int { return b.Score() - a.Score() })
	}
	if cfg.Preference != "none" {
		preferBots := cfg.Preference == "bot"
		slices.SortStableFunc(queue, func(a, b *Challenge) int {
			ab, bb := a.challenger().IsBot() == preferBots, b.challenger().IsBot() == preferBots
			switch {
			case ab && !bb:
				return -1
			case !ab && bb:
				return 1
			}
			return 0
		})
	}
}
