# golichess

golichess plays games on Lichess with your UCI chess engine. It logs in to a Lichess BOT account, accepts the challenges that match your config, and plays the moves that your engine picks.

golichess is a smaller Go port of [the Python lichess-bot project](https://github.com/lichess-bot-devs/lichess-bot). It plays only standard chess.

## Run the bot

You need these things:

- Go 1.25 or later.
- A UCI engine binary, such as Stockfish.
- A Lichess API token with the `bot:play` scope. You can [create the token on Lichess](https://lichess.org/account/oauth/token/create?scopes[]=bot:play).
- A Lichess account for the bot. If the account is not a BOT account yet, golichess upgrades it at startup. **The upgrade is permanent.** Lichess refuses to upgrade an account that has played a game.

To start the bot:

1. Build the binary.

	```sh
	go build .
	```

2. Copy the example config.

	```sh
	cp config.yml.example config.yml
	```

3. In `config.yml`, set `engine.path` to the path of your engine binary.

4. Set `token` to your token. To keep the token out of the file, set the `LICHESS_BOT_TOKEN` environment variable instead.

5. Start the bot.

	```sh
	./golichess -config config.yml
	```

	When the bot is ready for challenges, the log shows `connected to event stream`.

At startup, golichess also logs a `cpu` line. It shows the processor model, the number of CPUs, and the vector instruction sets that an engine can use, such as `avx2` or `asimddp`. `go_max_procs` is lower than `cpus` when a container has a CPU limit.

## Run several accounts

One golichess process can run several BOT accounts, each with its own engine and settings.

1. List the accounts under `accounts` in `config.yml`. The settings at the top level are the defaults for every account.

	```yaml
	max_concurrent_games: 2

	challenge:
	  concurrency: 2

	accounts:
	  - token_env: FIRST_BOT_TOKEN
	    engine:
	      path: "./engines/stockfish"
	  - token_env: SECOND_BOT_TOKEN
	    engine:
	      path: "./engines/other"
	    challenge:
	      concurrency: 1
	```

2. Give each account its own token. Set `token` to the token, or set `token_env` to the name of an environment variable that holds it. Remove `token` from the top level.

3. If you use `matchmaking.history_file`, give each account its own file.

4. Set `max_concurrent_games` to the number of games that all accounts together can play at the same time. The default is 1. A value of 0 means no limit.

5. Matchmaking doesn't challenge your other accounts in the file. To let your bots play each other, set `matchmake_between_accounts: true` at the top level. Challenges that you send by hand from one account to another are still accepted.

6. Start the bot. If one account can't log in, golichess exits.

These rules apply when you use `accounts`:

- A list in an account replaces the default list. The `engine.uci_options` of an account are added to the default options, and the account's value wins when both set the same option.
- `LICHESS_BOT_TOKEN` has no effect.
- `BOT_RELEASE` applies to every account that has no `release` setting.
- Each log line about an account has an `account` field.

[Game slots](#game-slots) explains how the accounts share `max_concurrent_games`.

## Run the bot with Docker

The image `ghcr.io/jamestjw/golichess` contains golichess but no engine. Mount your engine and your config into the container.

1. In `config.yml`, set `engine.path` to the path of the engine inside the container, such as `/engines/stockfish`.

2. Start the container.

	```sh
	docker run --rm \
		-e LICHESS_BOT_TOKEN \
		-v "$PWD/config.yml:/config/config.yml:ro" \
		-v "$PWD/engines:/engines:ro" \
		ghcr.io/jamestjw/golichess:0.1.0
	```

The image is based on Debian 12. An engine that is not statically linked must work with the libraries in that image.

To publish a new image, push a tag such as `v0.1.0`. The image tag has no `v`.

The image tag `latest` is the newest release.

## Install a service that updates itself

The scripts in `deploy/` run golichess with Docker Compose and systemd on a Linux host. A timer checks for new golichess and engine images every 15 minutes, and it restarts the bots when it finds one. The sample setup plays with [OxRequin](https://github.com/jamestjw/oxrequin).

1. Create the config files in `/opt/golichess`. The script uses `sudo`.

	```sh
	sh deploy/install.sh
	```

2. Set your token in `/opt/golichess/.env`, and check the settings in `/opt/golichess/config/config.yml`.

3. Run `sh deploy/install.sh` again to start the service.

4. Check that the log shows `connected to event stream`.

	```sh
	sudo journalctl -u golichess -f
	```

An update interrupts running games. The bots rejoin them after the restart.

To add a bot with another engine:

1. In `/opt/golichess/compose.yaml`, copy the `oxrequin` service and its volume under a new name. Set the image and the directory that it copies. The image must contain `cp`.
2. Mount the new volume in the `golichess` service, and add the new service to `depends_on`.
3. Add the token to `.env` and an account to `config/config.yml`.
4. Run `sudo systemctl restart golichess`.

The timer checks every image in `compose.yaml`, so it updates the new engine too.

To remove the service, run `sh deploy/uninstall.sh`. The script keeps the files in `/opt/golichess`.

## Stop the bot

Press Ctrl-C to stop the bot. It accepts no more challenges and leaves its running games.

If `quit_after_all_games_finish` is `true`, the bot finishes its running games before it exits. To leave those games early, press Ctrl-C a second time.

If golichess is still running after that, press Ctrl-C a third time to force it to exit.

## Command-line flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `-config` | `config.yml` | The path to the config file. |
| `-v` | off | Log at debug level. To also log each line that golichess exchanges with the engine, set `engine.debug` to `true`. |

## Configuration

`config.yml.example` lists the settings and says what each one does. Most settings are in one of these groups:

- `engine`: the engine binary, its UCI options, extra limits for the `go` command, the resign and draw rules, and the Polyglot opening books.
- `challenge`: the challenges that the bot accepts, and the number of games that it plays at the same time.
- `greeting`: the chat messages that the bot sends at the end of each game.
- `tournaments`: the teams whose [tournaments](#tournaments) the bot enters.
- `matchmaking`: when the bot challenges other bots, and which clocks, modes, and opponent ratings it uses.
- `accounts`: the accounts, when you [run several accounts](#run-several-accounts).

## Behavior

### Incoming challenges

- The bot declines a challenge that fails the `challenge` rules, and it sends Lichess the reason.
- `challenge.rating_below` and `challenge.rating_above` limit how far a challenger's rating can be from the bot's current rating. By default, they apply only to rated games. `challenge.rating_range_modes` changes that. `min_rating` and `max_rating` apply to every game.
- Any other challenge waits in a queue until a game slot is free. `challenge.sort_by` and `challenge.preference` set the order of the queue.

### Game slots

- `challenge.concurrency` sets the number of games that one account plays at the same time.
- `max_concurrent_games` sets the number of games that all accounts together play at the same time.
- When the accounts reach `max_concurrent_games`, they get the next free slots in the order that they asked for them.
- A challenge that matchmaking sends uses one of the `max_concurrent_games` slots until the opponent answers it or the bot cancels it.
- A game between two of your accounts uses two slots.
- The bot always plays the games that were already running when it started, even above the limits. It starts no other game until a slot is free.

### Moves

- The bot starts one engine process for each game.
- When `engine.polyglot` is enabled, the bot looks for each of its first `max_depth` moves in the opening books. It uses the first book in the list that has the position. If no book has it, the engine picks the move.
- The engine gets at most 10 seconds for the bot's first move. After that, it gets the real clock times, minus `move_overhead` milliseconds.
- When `engine.ponder` is `true`, the engine also thinks on the opponent's time.

### Resignations, draws, takebacks, and aborts

- When `resign_enabled` is `true`, the bot resigns after `resign_moves` moves in a row with an engine score at or below `resign_score`.
- When `offer_draw_enabled` is `true`, the bot offers or accepts a draw after `offer_draw_moves` moves in a row with an engine score within `offer_draw_score` of zero.
- The bot accepts up to `max_takebacks_accepted` takeback requests in a game, and it declines the rest.
- The bot aborts a game when nobody moves for `abort_time` seconds and at least one side has not made its first move.

### Tournaments

The bot can enter the Arena tournaments of a team. To enter the daily tournaments of [Daily Bot Tournaments](https://lichess.org/team/daily-bot-tournaments):

1. [Create a token](https://lichess.org/account/oauth/token/create?scopes[]=bot:play&scopes[]=tournament:write&scopes[]=team:write) with the `bot:play`, `tournament:write`, and `team:write` scopes.

2. Add the team to `config.yml`.

	```yaml
	tournaments:
	  teams:
	    - daily-bot-tournaments
	```

The bot joins the team when it starts. Without the `team:write` scope, join the team on Lichess by hand.

- It enters an Arena that allows bots and has standard chess, when the clock and the mode pass the `challenge` rules. It doesn't enter Swiss tournaments.
- It joins up to 5 minutes before the start, when it has a free game slot. It joins late if no slot is free then.
- A tournament uses one game slot until it ends, and one of the account's `challenge.concurrency` games. When `challenge.concurrency` is 1, the bot declines challenges during a tournament.
- An account is in one tournament at a time.
- With several accounts, only one account enters each tournament, so your bots don't play each other. They take turns. With `matchmake_between_accounts: true`, every account that has a free game slot enters.
- When you stop golichess, it withdraws from the tournament.

### Matchmaking

When `matchmaking.allow_matchmaking` is `true`, the bot challenges other bots. It sends the first challenge after `challenge_timeout` minutes without a game.

The bot picks each challenge this way:

- It picks a clock and a mode at random among those that have a suitable bot online.
- It picks a random opponent among the suitable bots. `rating_preference` can favor stronger or weaker bots.
- It prefers bots with an established rating at that speed. A provisional rating usually means that the bot rarely plays that speed.

The bot waits between challenges:

- It cancels a challenge that nobody answers within 25 seconds.
- It waits at least 1 minute between challenges. Each attempt in a row that gets no game doubles the wait, up to 8 minutes. The wait goes back to 1 minute when a game starts.
- When Lichess rate limits the bot's challenges, it pauses matchmaking for 5 minutes. Each further rate limit in a row doubles the pause, up to 1 hour.
- When the bot reaches its daily limit of games against bots, it pauses matchmaking for the time that Lichess gives.

### Bots that matchmaking skips

The bot stops challenging another bot for a while in these cases:

| Case | First skip | Each further time | What clears the count |
| --- | --- | --- | --- |
| The other bot leaves a game without making its first move. | 1 day | Doubles, up to 30 days | A game in which both sides move |
| The other bot declines, and `challenge_filter` is `"coarse"` or `"fine"`. | 1 day | Doubles, up to 30 days | An accepted challenge, if the skip covers all challenges |
| Lichess rejects the challenge. | 1 day | Doubles, up to 30 days | An accepted challenge |
| The other bot refuses 2 challenges in a row. | 7 days | Doubles, up to 90 days | An accepted challenge |
| The other bot declines because it doesn't play bots. | 90 days | 90 days | An accepted challenge |
| The other bot reached its daily limit of games against bots. | Until Lichess allows a challenge | The same | Not applicable |

- **No first move.** This rule applies whichever side sent the challenge. The bot also declines challenges from the other bot during the skip.
- **Declines with `"fine"`.** A decline for the time control skips only that speed, and a decline for the mode skips only that mode. A decline for any other reason skips all challenges.
- **Refusals.** A refusal is a challenge that the other bot declines, that nobody answers, or that Lichess rejects. A decline for the time control is not a refusal. A decline that asks for a rated or casual game is not a refusal if `challenge_mode` allows that mode.

To keep these skips when you restart the bot, set `matchmaking.history_file`.

### Chat

When a game starts, the bot posts the `!version` line in the player and spectator chats. It answers these commands:

| Command | Answer |
| --- | --- |
| `!help` | The list of commands. |
| `!wait` | The bot waits 60 seconds before it aborts the game. The command works only before both sides have moved. |
| `!name` | The names of the bot and its engine. |
| `!version` | The engine name, and the golichess commit and its date. If you set `release`, the answer starts with its value, such as `MyBot 1.2`. The `BOT_RELEASE` environment variable is the default for `release`. |
| `!eval` | The engine's last evaluation. The bot gives it in the spectator chat, but not to its opponent. |
| `!queue` | The players whose challenges are in the queue. |

When a game ends, the bot posts the `greeting` messages from the config. `{recap}` in a message becomes a summary of the game from the engine's evaluations, such as this one:

> I was winning from move 26 (+2.10). Biggest swing: +0.31 to +2.10 after 25...Qxb2. Median per move: 31.5M nodes, depth 27.

Scores use the standard White-relative convention: positive favors White and negative favors Black. The recap is empty if a side made no move, or if the engine evaluated no positions. The bot does not send an empty message.

Lichess rejects messages longer than 140 characters. If the whole recap does not fit in the message, the bot leaves out the sentences that do not fit.

### Connection problems

The bot reconnects when Lichess drops a stream. When Lichess rate limits a type of request, the bot sends no more requests of that type until the limit ends. It then retries a move that was rate limited.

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

One test plays a short game against a fake Lichess server, with Stockfish on both sides. If `stockfish` is not on your `PATH`, Go skips that test.
