# golichess

golichess plays games on Lichess with your UCI chess engine. It logs in to a Lichess BOT account, accepts the challenges that match your config, and sends each move that your engine picks.

golichess is a smaller Go port of [the Python lichess-bot project](https://github.com/lichess-bot-devs/lichess-bot). It plays standard chess only.

## Run the bot

You need:

- Go 1.25 or later.
- A UCI engine binary, such as Stockfish.
- A Lichess API token with the `bot:play` scope. You can [create the token on Lichess](https://lichess.org/account/oauth/token/create?scopes[]=bot:play).

To start the bot:

1. Build the binary.

	```sh
	go build .
	```

2. Copy the example config.

	```sh
	cp config.yml.example config.yml
	```

3. In `config.yml`, set `token` to your token and `engine.path` to your engine binary. To keep the token out of the file, set the `LICHESS_BOT_TOKEN` environment variable instead.

4. Start the bot.

	```sh
	./golichess -config config.yml
	```

	The log shows `connected to event stream` when the bot is ready for challenges.

If the account is not a BOT account yet, the bot upgrades it when it starts. The upgrade is permanent. Lichess refuses the upgrade for an account that has played a game.

## Stop the bot

Press Ctrl-C once to stop accepting challenges. The bot then leaves its running games. If `quit_after_all_games_finish` is `true`, the bot finishes its running games first.

Press Ctrl-C a second time to quit at once.

## Command-line flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `-config` | `config.yml` | The path to the config file. |
| `-v` | off | Log at debug level. Set `engine.debug: true` to also log each line sent to and from the engine. |

## Configuration

`config.yml.example` lists every setting, with a comment that says what the setting does. The settings are in these groups:

- `engine`: the engine binary, its UCI options, pondering, extra `go` limits, the resign and draw rules, and the Polyglot opening books.
- `challenge`: the challenges that the bot accepts, and the number of games that it plays at the same time.
- `greeting`: the chat messages that the bot sends at the end of each game.
- `matchmaking`: when the bot challenges other bots, and which clocks, modes, and opponent ratings it uses.

## What the bot does

- It declines a challenge that fails the `challenge` rules, and it sends Lichess the reason.
- It queues accepted challenges until it has a free game slot. `challenge.concurrency` sets the number of slots.
- It starts one engine process for each game.
- It plays a move from the `engine.polyglot` opening books, without asking the engine, for the first `max_depth` moves of each side. It tries the books in order and uses the first one that has the position.
- It gives the engine the real clock times, minus `move_overhead` milliseconds.
- It gives the engine 10 seconds for the bot's first move.
- It ponders on the opponent's time when `engine.ponder` is `true`.
- It resigns when the engine score is at or below `resign_score` for `resign_moves` moves in a row. `resign_enabled` turns this on.
- It offers or accepts a draw when the engine score is within `offer_draw_score` of zero for `offer_draw_moves` moves in a row. `offer_draw_enabled` turns this on.
- It answers takeback requests, and it accepts up to `max_takebacks_accepted` of them.
- It aborts a game when nobody moves for `abort_time` seconds before each side has made a move.
- It avoids a bot that leaves a game without making its first move, whichever side sent the challenge. It does not challenge that bot, and it declines its challenges, for a day. Each further no-show doubles the time, up to 30 days, and a game where both sides move clears the count. Set `matchmaking.history_file` to keep this across restarts.
- It challenges a random online bot when `matchmaking.allow_matchmaking` is `true` and the bot has had no game for `challenge_timeout` minutes. It picks the clock and mode at random among the ones that have a suitable bot online, so it does not waste a turn on a clock no online bot will play. It prefers bots whose rating at that speed is not provisional, because a provisional rating usually means the bot rarely plays that speed.
- It cancels a challenge that nobody answers within 25 seconds. It waits at least a minute between challenges. Each attempt in a row that gets no game doubles that wait, up to 8 minutes: no suitable bot online, a decline, an unanswered challenge, or a challenge that Lichess rejects. The wait goes back to a minute when a game starts.
- It pauses matchmaking for the time that Lichess gives when the bot reaches its daily limit of games against bots.
- It skips an opponent that has reached its own daily limit of games against bots until Lichess allows a challenge again. With `matchmaking.history_file` set, this survives restarts.
- With `matchmaking.challenge_filter` set, it stops challenging a bot that declines, for a day. With `"fine"`, a decline for the time control, the mode, or the variant only stops challenges at that speed, in that mode, or in standard chess. Each further decline for the same thing doubles the time, up to 30 days, and an accepted challenge clears the count for whole-bot declines. With `matchmaking.history_file` set, this survives restarts.
- It pauses matchmaking, for 5 minutes and then up to an hour, when Lichess rate limits the bot's challenges.
- It stops challenging a bot for 7 days after 3 refusals in a row, and doubles that each further refusal, up to 90 days. A refusal is a challenge that is declined for a reason matchmaking can never meet, left unanswered, or rejected by Lichess. Only a time-control decline, or a rated or casual decline that `challenge_mode` allows, is not a refusal; matchmaking only sends standard chess, so a variant decline is one. An accepted challenge clears the count. A bot that declines because it doesn't play bots is skipped for 90 days straight away. Set `matchmaking.history_file` to keep this record across restarts.
- It posts the `!version` line in the player and spectator chats when a game starts.
- It answers the chat commands `!help`, `!wait`, `!name`, `!version`, `!eval`, and `!queue`. `!version` gives the golichess commit and its date, the engine name, and the `BOT_RELEASE` environment variable when it is set, such as `BOT_RELEASE="MyBot 1.2 (built 2026-12-17)"`.
- It reconnects when Lichess drops a stream, and it waits out Lichess rate limits.

## Features left out of the port

golichess does not support these features of the Python lichess-bot:

- Chess variants and correspondence games.
- Online opening books and endgame tablebases.
- Matchmaking `overrides` and `online_block_list`.
- PGN game records.
- XBoard engines and homemade Python engines.

## Run the tests

```sh
go test ./...
```

The test plays a short game against a fake Lichess server, with Stockfish on both sides. Go skips the test when `stockfish` is not on your `PATH`.
