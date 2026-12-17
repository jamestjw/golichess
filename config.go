package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Token                   string          `yaml:"token"`
	URL                     string          `yaml:"url"`
	Engine                  EngineConfig    `yaml:"engine"`
	AbortTime               int             `yaml:"abort_time"`
	FakeThinkTime           bool            `yaml:"fake_think_time"`
	RateLimitingDelay       int             `yaml:"rate_limiting_delay"`
	MoveOverhead            int             `yaml:"move_overhead"`
	MaxTakebacksAccepted    int             `yaml:"max_takebacks_accepted"`
	QuitAfterAllGamesFinish bool            `yaml:"quit_after_all_games_finish"`
	Challenge               ChallengeConfig `yaml:"challenge"`
	Greeting                GreetingConfig  `yaml:"greeting"`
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
	BulletRequiresIncrement     bool     `yaml:"bullet_requires_increment"`
	MaxSimultaneousGamesPerUser int      `yaml:"max_simultaneous_games_per_user"`
}

type GreetingConfig struct {
	Hello             string `yaml:"hello"`
	Goodbye           string `yaml:"goodbye"`
	HelloSpectators   string `yaml:"hello_spectators"`
	GoodbyeSpectators string `yaml:"goodbye_spectators"`
}

func defaultConfig() Config {
	return Config{
		URL:          "https://lichess.org/",
		AbortTime:    30,
		MoveOverhead: 2000,
		Engine: EngineConfig{
			DrawOrResign: DrawOrResign{
				ResignScore:      -1000,
				ResignMoves:      3,
				OfferDrawEnabled: true,
				OfferDrawScore:   0,
				OfferDrawMoves:   10,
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
			MaxSimultaneousGamesPerUser: 5,
		},
	}
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := defaultConfig()
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if tok := os.Getenv("LICHESS_BOT_TOKEN"); tok != "" {
		cfg.Token = tok
	}
	if !strings.HasSuffix(cfg.URL, "/") {
		cfg.URL += "/"
	}
	return &cfg, cfg.validate()
}

func (c *Config) validate() error {
	var errs []error
	if c.Token == "" {
		errs = append(errs, errors.New("token is required (or set LICHESS_BOT_TOKEN)"))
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
	for name := range c.Engine.UCIOptions {
		switch strings.ToLower(name) {
		case "ponder", "uci_chess960", "uci_variant", "uci_opponent", "multipv":
			errs = append(errs, fmt.Errorf("engine.uci_options: %q is managed by the bot", name))
		}
	}
	return errors.Join(errs...)
}
