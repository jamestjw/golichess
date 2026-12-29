package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Token                   string            `yaml:"token"`
	TokenEnv                string            `yaml:"token_env"`
	URL                     string            `yaml:"url"`
	Release                 string            `yaml:"release"`
	Engine                  EngineConfig      `yaml:"engine"`
	AbortTime               int               `yaml:"abort_time"`
	FakeThinkTime           bool              `yaml:"fake_think_time"`
	RateLimitingDelay       int               `yaml:"rate_limiting_delay"`
	MoveOverhead            int               `yaml:"move_overhead"`
	MaxTakebacksAccepted    int               `yaml:"max_takebacks_accepted"`
	QuitAfterAllGamesFinish bool              `yaml:"quit_after_all_games_finish"`
	Challenge               ChallengeConfig   `yaml:"challenge"`
	Greeting                GreetingConfig    `yaml:"greeting"`
	Matchmaking             MatchmakingConfig `yaml:"matchmaking"`
	Tournaments             TournamentConfig  `yaml:"tournaments"`
}

type TournamentConfig struct {
	Teams []string `yaml:"teams"`
}

type FileConfig struct {
	MaxConcurrentGames       int
	MatchmakeBetweenAccounts bool
	Accounts                 []*Config
}

type configDocument struct {
	Config                   `yaml:",inline"`
	MatchmakeBetweenAccounts bool        `yaml:"matchmake_between_accounts"`
	MaxConcurrentGames       *int        `yaml:"max_concurrent_games"`
	Accounts                 []yaml.Node `yaml:"accounts"`
}

type MatchmakingConfig struct {
	AllowMatchmaking          bool     `yaml:"allow_matchmaking"`
	AllowDuringGames          bool     `yaml:"allow_during_games"`
	ChallengeTimeout          int      `yaml:"challenge_timeout"`
	ChallengeInitialTime      []int    `yaml:"challenge_initial_time"`
	ChallengeIncrement        []int    `yaml:"challenge_increment"`
	ChallengeMode             string   `yaml:"challenge_mode"`
	OpponentMinRating         int      `yaml:"opponent_min_rating"`
	OpponentMaxRating         int      `yaml:"opponent_max_rating"`
	OpponentRatingDifference  *int     `yaml:"opponent_rating_difference"`
	OpponentRatingBelow       *int     `yaml:"opponent_rating_below"`
	OpponentRatingAbove       *int     `yaml:"opponent_rating_above"`
	RatingPreference          string   `yaml:"rating_preference"`
	ChallengeFilter           string   `yaml:"challenge_filter"`
	BlockList                 []string `yaml:"block_list"`
	IncludeChallengeBlockList bool     `yaml:"include_challenge_block_list"`
	HistoryFile               string   `yaml:"history_file"`
}

type EngineConfig struct {
	Path          string         `yaml:"path"`
	Args          []string       `yaml:"args"`
	WorkingDir    string         `yaml:"working_dir"`
	Debug         bool           `yaml:"debug"`
	SilenceStderr bool           `yaml:"silence_stderr"`
	Ponder        bool           `yaml:"ponder"`
	UCIOptions    map[string]any `yaml:"uci_options"`
	GoCommands    GoCommands     `yaml:"go_commands"`
	DrawOrResign  DrawOrResign   `yaml:"draw_or_resign"`
	Polyglot      PolyglotConfig `yaml:"polyglot"`
}

type PolyglotConfig struct {
	Enabled   bool     `yaml:"enabled"`
	Books     []string `yaml:"books"`
	MaxDepth  int      `yaml:"max_depth"`
	Selection string   `yaml:"selection"`
	MinWeight int      `yaml:"min_weight"`
}

type GoCommands struct {
	Depth    int `yaml:"depth"`
	Nodes    int `yaml:"nodes"`
	Movetime int `yaml:"movetime"`
}

type DrawOrResign struct {
	ResignEnabled    bool `yaml:"resign_enabled"`
	ResignScore      int  `yaml:"resign_score"`
	ResignMoves      int  `yaml:"resign_moves"`
	OfferDrawEnabled bool `yaml:"offer_draw_enabled"`
	OfferDrawScore   int  `yaml:"offer_draw_score"`
	OfferDrawMoves   int  `yaml:"offer_draw_moves"`
}

type ChallengeConfig struct {
	Concurrency                 int      `yaml:"concurrency"`
	SortBy                      string   `yaml:"sort_by"`
	Preference                  string   `yaml:"preference"`
	AcceptBot                   bool     `yaml:"accept_bot"`
	OnlyBot                     bool     `yaml:"only_bot"`
	MaxIncrement                int      `yaml:"max_increment"`
	MinIncrement                int      `yaml:"min_increment"`
	MaxBase                     int      `yaml:"max_base"`
	MinBase                     int      `yaml:"min_base"`
	TimeControls                []string `yaml:"time_controls"`
	Modes                       []string `yaml:"modes"`
	BlockList                   []string `yaml:"block_list"`
	AllowList                   []string `yaml:"allow_list"`
	MinRating                   int      `yaml:"min_rating"`
	MaxRating                   int      `yaml:"max_rating"`
	RatingDifference            *int     `yaml:"rating_difference"`
	RatingBelow                 *int     `yaml:"rating_below"`
	RatingAbove                 *int     `yaml:"rating_above"`
	RatingRangeModes            []string `yaml:"rating_range_modes"`
	BulletRequiresIncrement     bool     `yaml:"bullet_requires_increment"`
	MaxSimultaneousGamesPerUser int      `yaml:"max_simultaneous_games_per_user"`
}

type GreetingConfig struct {
	Goodbye           string `yaml:"goodbye"`
	GoodbyeSpectators string `yaml:"goodbye_spectators"`
}

func defaultConfig() Config {
	return Config{
		URL:          "https://lichess.org/",
		AbortTime:    30,
		MoveOverhead: 300,
		Engine: EngineConfig{
			DrawOrResign: DrawOrResign{
				ResignScore:      -1000,
				ResignMoves:      3,
				OfferDrawEnabled: true,
				OfferDrawScore:   0,
				OfferDrawMoves:   10,
			},
			Polyglot: PolyglotConfig{
				MaxDepth:  8,
				Selection: "weighted_random",
				MinWeight: 1,
			},
		},
		Challenge: ChallengeConfig{
			Concurrency:                 1,
			SortBy:                      "best",
			Preference:                  "none",
			AcceptBot:                   true,
			MaxIncrement:                180,
			MaxBase:                     10800,
			TimeControls:                []string{"bullet", "blitz", "rapid", "classical"},
			Modes:                       []string{"casual", "rated"},
			MaxRating:                   4000,
			RatingRangeModes:            []string{"rated"},
			MaxSimultaneousGamesPerUser: 5,
		},
		Matchmaking: MatchmakingConfig{
			ChallengeTimeout:     30,
			ChallengeInitialTime: []int{60, 180},
			ChallengeIncrement:   []int{1, 2},
			ChallengeMode:        "random",
			OpponentMinRating:    600,
			OpponentMaxRating:    4000,
			RatingPreference:     "none",
			ChallengeFilter:      "none",
		},
	}
}

func LoadConfig(path string) (*FileConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := parseConfig(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	file := &FileConfig{MatchmakeBetweenAccounts: doc.MatchmakeBetweenAccounts}
	if doc.MaxConcurrentGames != nil {
		file.MaxConcurrentGames = *doc.MaxConcurrentGames
	} else if len(doc.Accounts) > 0 {
		file.MaxConcurrentGames = 1
	}
	if file.MaxConcurrentGames < 0 {
		return nil, errors.New("max_concurrent_games must not be negative")
	}

	if len(doc.Accounts) == 0 {
		cfg := &doc.Config
		cfg.resolve()
		if tok := os.Getenv("LICHESS_BOT_TOKEN"); tok != "" {
			cfg.Token = tok
		}
		file.Accounts = []*Config{cfg}
		return file, cfg.validate()
	}

	if doc.Token != "" || doc.TokenEnv != "" {
		return nil, errors.New("with accounts, set token or token_env in each account instead of at the top level")
	}
	var errs []error
	for i := range doc.Accounts {
		// Each account decodes over its own parse of the file, because decoding
		// into a copy would write to maps and pointers shared by all accounts.
		base, err := parseConfig(data)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		cfg := &base.Config
		if err := doc.Accounts[i].Decode(cfg); err != nil {
			return nil, fmt.Errorf("parse %s: accounts[%d]: %w", path, i, err)
		}
		cfg.resolve()
		if err := cfg.validate(); err != nil {
			errs = append(errs, fmt.Errorf("accounts[%d]: %w", i, err))
		}
		file.Accounts = append(file.Accounts, cfg)
	}
	errs = append(errs, file.validateDistinct()...)
	return file, errors.Join(errs...)
}

func parseConfig(data []byte) (*configDocument, error) {
	doc := &configDocument{Config: defaultConfig()}
	return doc, yaml.Unmarshal(data, doc)
}

func (c *Config) resolve() {
	if c.TokenEnv != "" {
		c.Token = os.Getenv(c.TokenEnv)
	}
	if c.Release == "" {
		c.Release = os.Getenv("BOT_RELEASE")
	}
	if !strings.HasSuffix(c.URL, "/") {
		c.URL += "/"
	}
}

func (f *FileConfig) validateDistinct() []error {
	var errs []error
	tokens, histories := map[string]int{}, map[string]int{}
	for i, cfg := range f.Accounts {
		if cfg.Token != "" {
			if first, ok := tokens[cfg.Token]; ok {
				errs = append(errs, fmt.Errorf("accounts[%d] and accounts[%d] have the same token", first, i))
			} else {
				tokens[cfg.Token] = i
			}
		}
		if cfg.Matchmaking.HistoryFile == "" {
			continue
		}
		path, err := filepath.Abs(cfg.Matchmaking.HistoryFile)
		if err != nil {
			errs = append(errs, fmt.Errorf("accounts[%d]: matchmaking.history_file: %w", i, err))
			continue
		}
		if first, ok := histories[path]; ok {
			errs = append(errs, fmt.Errorf("accounts[%d] and accounts[%d] have the same matchmaking.history_file; give each account its own", first, i))
		} else {
			histories[path] = i
		}
	}
	return errs
}

func (c *Config) validate() error {
	var errs []error
	if c.Token == "" {
		errs = append(errs, errors.New("token is required (or set token_env to the name of an environment variable that holds it)"))
	}
	if c.Engine.Path == "" {
		errs = append(errs, errors.New("engine.path is required"))
	} else if _, err := os.Stat(c.Engine.Path); err != nil {
		errs = append(errs, fmt.Errorf("engine.path: %w", err))
	}
	if c.Challenge.Concurrency < 1 {
		errs = append(errs, errors.New("challenge.concurrency must be at least 1"))
	}
	switch c.Challenge.SortBy {
	case "best", "first":
	default:
		errs = append(errs, fmt.Errorf("challenge.sort_by must be \"best\" or \"first\", got %q", c.Challenge.SortBy))
	}
	switch c.Challenge.Preference {
	case "none", "human", "bot":
	default:
		errs = append(errs, fmt.Errorf("challenge.preference must be \"none\", \"human\" or \"bot\", got %q", c.Challenge.Preference))
	}
	for _, mode := range c.Challenge.RatingRangeModes {
		if mode != "casual" && mode != "rated" {
			errs = append(errs, fmt.Errorf("challenge.rating_range_modes must contain only \"casual\" and \"rated\", got %q", mode))
		}
	}
	errs = append(errs, notNegative("challenge", map[string]*int{
		"rating_difference": c.Challenge.RatingDifference,
		"rating_below":      c.Challenge.RatingBelow,
		"rating_above":      c.Challenge.RatingAbove,
	})...)
	errs = append(errs, c.Matchmaking.validate()...)
	errs = append(errs, c.Tournaments.validate()...)
	errs = append(errs, c.Engine.Polyglot.validate()...)
	for name := range c.Engine.UCIOptions {
		switch strings.ToLower(name) {
		case "ponder", "uci_chess960", "uci_variant", "uci_opponent", "multipv":
			errs = append(errs, fmt.Errorf("engine.uci_options: %q is managed by the bot", name))
		}
	}
	return errors.Join(errs...)
}

func (m *MatchmakingConfig) validate() []error {
	var errs []error
	if m.ChallengeTimeout < 1 {
		errs = append(errs, errors.New("matchmaking.challenge_timeout must be at least 1 minute"))
	}
	switch m.ChallengeMode {
	case "casual", "rated", "random":
	default:
		errs = append(errs, fmt.Errorf("matchmaking.challenge_mode must be \"casual\", \"rated\" or \"random\", got %q", m.ChallengeMode))
	}
	switch m.RatingPreference {
	case "none", "high", "low":
	default:
		errs = append(errs, fmt.Errorf("matchmaking.rating_preference must be \"none\", \"high\" or \"low\", got %q", m.RatingPreference))
	}
	switch m.ChallengeFilter {
	case "none", "coarse", "fine":
	default:
		errs = append(errs, fmt.Errorf("matchmaking.challenge_filter must be \"none\", \"coarse\" or \"fine\", got %q", m.ChallengeFilter))
	}
	if m.AllowMatchmaking && (len(m.ChallengeInitialTime) == 0 || len(m.ChallengeIncrement) == 0) {
		errs = append(errs, errors.New("matchmaking.challenge_initial_time and matchmaking.challenge_increment need at least one value each"))
	}
	if m.OpponentMinRating > m.OpponentMaxRating {
		errs = append(errs, errors.New("matchmaking.opponent_min_rating is above opponent_max_rating"))
	}
	return append(errs, notNegative("matchmaking", map[string]*int{
		"opponent_rating_difference": m.OpponentRatingDifference,
		"opponent_rating_below":      m.OpponentRatingBelow,
		"opponent_rating_above":      m.OpponentRatingAbove,
	})...)
}

func notNegative(section string, values map[string]*int) []error {
	var errs []error
	for name, v := range values {
		if v != nil && *v < 0 {
			errs = append(errs, fmt.Errorf("%s.%s must not be negative", section, name))
		}
	}
	return errs
}

func (p *PolyglotConfig) validate() []error {
	if !p.Enabled {
		return nil
	}
	var errs []error
	if len(p.Books) == 0 {
		errs = append(errs, errors.New("engine.polyglot.books needs at least one book when polyglot is enabled"))
	}
	if p.MaxDepth < 1 {
		errs = append(errs, errors.New("engine.polyglot.max_depth must be at least 1"))
	}
	switch p.Selection {
	case "weighted_random", "uniform_random", "best_move":
	default:
		errs = append(errs, fmt.Errorf("engine.polyglot.selection must be \"weighted_random\", \"uniform_random\" or \"best_move\", got %q", p.Selection))
	}
	if p.MinWeight < 0 {
		errs = append(errs, errors.New("engine.polyglot.min_weight must not be negative"))
	}
	return errs
}
