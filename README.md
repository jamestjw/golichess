# golichess

Connects a UCI engine to a Lichess BOT account. A slimmed-down Go port of
[lichess-bot](https://github.com/lichess-bot-devs/lichess-bot): standard chess only.

## Run

```sh
go build .
cp config.yml.example config.yml   # set token and engine.path
./golichess -config config.yml   # add -v for debug logs
```

On a fresh account, `-u` upgrades it to a BOT account. Lichess only allows this
for accounts that have not played any games, and it cannot be undone.

Ctrl-C stops accepting challenges and leaves running games, or waits for them
when `quit_after_all_games_finish` is set. Press it again to quit now.

## What it does

- Accepts or declines incoming challenges using the `challenge` config, and
  queues accepted challenges up to `concurrency` games at a time.
- Runs one engine process per game. It uses the real clock (`wtime`/`btime`/`winc`/`binc`),
  takes 10s for each side's first move, and ponders with `ponderhit` when enabled.
- Resigns and offers or accepts draws based on engine scores, answers takebacks,
  aborts inactive games, and sends greetings.
- Answers the chat commands `!help`, `!wait`, `!name`, `!eval` and `!queue`.
- Reconnects dropped event and game streams, retries failed lichess requests, and
  honours rate limits.

Left out of the Python version: variants, correspondence games, polyglot books,
online books and tablebases, matchmaking, PGN records, XBoard and homemade engines.

## Test

`go test ./...` plays a short game against a fake Lichess server, with Stockfish
on both sides. It is skipped when `stockfish` is not on `PATH`.

## License

AGPL-3.0, the same as the lichess-bot project it is ported from.
