package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

func main() {
	configPath := flag.String("config", "config.yml", "path to the config file")
	verbose := flag.Bool("v", false, "debug logging")
	flag.Parse()

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	if err := run(*configPath); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func run(configPath string) error {
	logCPU()
	file, err := LoadConfig(configPath)
	if err != nil {
		return err
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	gameCtx, stopGames := context.WithCancel(context.Background())
	defer stopGames()
	go handleSignals(stop, stopGames)

	slots := NewGameSlots(file.MaxConcurrentGames)
	arenas := NewArenaBoard(file.MatchmakeBetweenAccounts)
	var bots []*Bot
	users := map[string]bool{}
	for i, cfg := range file.Accounts {
		bot, err := login(ctx, cfg, slots, len(file.Accounts) > 1)
		if err == nil && users[bot.profile.ID] {
			err = fmt.Errorf("%s is already used by another account in the config", bot.profile.Username)
		}
		if err != nil {
			if len(file.Accounts) > 1 {
				err = fmt.Errorf("accounts[%d]: %w", i, err)
			}
			return err
		}
		users[bot.profile.ID] = true
		bot.arenas = arenas
		if len(cfg.Tournaments.Teams) > 0 {
			arenas.Register(bot.profile.ID)
		}
		bots = append(bots, bot)
	}

	if !file.MatchmakeBetweenAccounts {
		separateAccounts(bots)
	}
	if file.MaxConcurrentGames > 0 {
		slog.Info("limiting games across all accounts", "accounts", len(bots), "max_concurrent_games", file.MaxConcurrentGames)
	}
	var wg sync.WaitGroup
	for _, bot := range bots {
		botGameCtx := gameCtx
		if !bot.cfg.QuitAfterAllGamesFinish {
			botGameCtx = ctx
		}
		bot.log.Info("starting", "user", bot.profile.Username, "engine", bot.cfg.Engine.Path, "concurrency", bot.cfg.Challenge.Concurrency)
		wg.Go(func() { bot.Run(ctx, botGameCtx) })
	}
	wg.Wait()
	slog.Info("bye")
	return nil
}

func separateAccounts(bots []*Bot) {
	for _, bot := range bots {
		for _, other := range bots {
			if other != bot {
				bot.mm.neverChallenge(other.profile.Username)
			}
		}
	}
}

func login(ctx context.Context, cfg *Config, slots *GameSlots, labelLogs bool) (*Bot, error) {
	book, err := LoadOpeningBook(cfg.Engine.Polyglot)
	if err != nil {
		return nil, err
	}
	li, err := NewClient(cfg.URL, cfg.Token)
	if err != nil {
		return nil, err
	}
	if err := li.CheckToken(ctx); err != nil {
		return nil, err
	}
	profile, err := li.Profile(ctx)
	if err != nil {
		return nil, fmt.Errorf("get profile: %w", err)
	}
	if labelLogs {
		li.log = li.log.With("account", profile.Username)
	}
	if len(cfg.Tournaments.Teams) > 0 && !li.HasScope("tournament:write") {
		return nil, errors.New("tournaments.teams needs a token with the tournament:write scope")
	}
	if profile.Title != "BOT" {
		li.log.Info("upgrading to BOT account", "user", profile.Username)
		if err := li.UpgradeToBot(ctx); err != nil {
			return nil, fmt.Errorf("upgrade to BOT account: %w", err)
		}
		li.log.Info("upgraded to BOT account")
	}
	return NewBot(cfg, li, profile, book, slots), nil
}

func handleSignals(stop, stopGames context.CancelFunc) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	slog.Info("shutting down")
	stop()
	<-sig
	slog.Info("quitting now")
	stopGames()
	<-sig
	os.Exit(1)
}
