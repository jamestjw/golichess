package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	configPath := flag.String("config", "config.yml", "path to the config file")
	verbose := flag.Bool("v", false, "debug logging")
	upgrade := flag.Bool("u", false, "upgrade the account to a BOT account")
	flag.Parse()

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	if err := run(*configPath, *upgrade); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func run(configPath string, upgrade bool) error {
	cfg, err := LoadConfig(configPath)
	if err != nil {
		return err
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	gameCtx, stopGames := context.WithCancel(context.Background())
	defer stopGames()
	go handleSignals(cfg, stop, stopGames)

	li, err := NewClient(cfg.URL, cfg.Token)
	if err != nil {
		return err
	}
	if err := li.CheckToken(ctx); err != nil {
		return err
	}
	profile, err := li.Profile(ctx)
	if err != nil {
		return fmt.Errorf("get profile: %w", err)
	}
	if profile.Title != "BOT" {
		if !upgrade {
			return fmt.Errorf("%s is not a BOT account; run with -u to upgrade it (this cannot be undone)", profile.Username)
		}
		if err := li.UpgradeToBot(ctx); err != nil {
			return fmt.Errorf("upgrade to BOT account: %w", err)
		}
		slog.Info("upgraded to BOT account")
	}

	slog.Info("starting", "user", profile.Username, "engine", cfg.Engine.Path, "concurrency", cfg.Challenge.Concurrency)
	NewBot(cfg, li, profile).Run(ctx, gameCtx)
	slog.Info("bye")
	return nil
}

func handleSignals(cfg *Config, stop, stopGames context.CancelFunc) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	slog.Info("shutting down")
	stop()
	if !cfg.QuitAfterAllGamesFinish {
		stopGames()
	}
	<-sig
	slog.Info("quitting now")
	stopGames()
	<-sig
	os.Exit(1)
}
