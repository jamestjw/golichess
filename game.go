package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	gameStreamIdle = 30 * time.Second
	firstMoveTime  = 10 * time.Second
)

type GameState struct {
	Type      string `json:"type"`
	Moves     string `json:"moves"`
	Wtime     int64  `json:"wtime"`
	Btime     int64  `json:"btime"`
	Winc      int64  `json:"winc"`
	Binc      int64  `json:"binc"`
	Status    string `json:"status"`
	Winner    string `json:"winner"`
	Wdraw     bool   `json:"wdraw"`
	Bdraw     bool   `json:"bdraw"`
	Wtakeback bool   `json:"wtakeback"`
	Btakeback bool   `json:"btakeback"`
}

type GameFull struct {
	ID           string `json:"id"`
	TournamentID string `json:"tournamentId"`
	Rated        bool   `json:"rated"`
	Speed        string `json:"speed"`
	Variant      struct {
		Key string `json:"key"`
	} `json:"variant"`
	Perf struct {
		Name string `json:"name"`
	} `json:"perf"`
	Clock *struct {
		Initial   int64 `json:"initial"`
		Increment int64 `json:"increment"`
	} `json:"clock"`
	White      Player    `json:"white"`
	Black      Player    `json:"black"`
	InitialFen string    `json:"initialFen"`
	State      GameState `json:"state"`
}

type ChatLine struct {
	Username string `json:"username"`
	Text     string `json:"text"`
	Room     string `json:"room"`
}

type Game struct {
	bot    *Bot
	cfg    *Config
	li     *Client
	log    *slog.Logger
	id     string
	engine *Engine

	full      GameFull
	state     GameState
	isWhite   bool
	me, opp   Player
	lastMoves *string
	greeted   bool
	scores    []int
	evals     []evaluation
	takebacks int
	ended     bool
	aborted   bool

	abortAt     time.Time
	terminateAt time.Time
}

type gameResult struct {
	id       string
	opponent string
	noShow   bool
	played   bool
}

func (g *Game) result() gameResult {
	aborted := g.aborted || g.state.Status == "aborted" || g.state.Status == "noStart"
	return gameResult{
		id:       g.id,
		opponent: g.opp.Name,
		noShow:   aborted && g.opp.IsBot() && g.abortable() && !g.botToMove(),
		played:   !g.abortable(),
	}
}

func (b *Bot) playGame(ctx context.Context, id string, log *slog.Logger) (gameResult, error) {
	g := &Game{bot: b, cfg: b.cfg, li: b.li, log: log, id: id}
	defer func() { g.engine.Quit() }()
	for {
		err := g.runStream(ctx)
		if g.over() || errors.Is(err, errExitGame) {
			return g.result(), nil
		}
		if ctx.Err() != nil {
			log.Info("leaving game")
			return g.result(), nil
		}
		var he *handlerError
		if errors.As(err, &he) {
			return g.result(), he.err
		}
		if !g.li.IsGameOngoing(ctx, id) {
			log.Info("game is no longer ongoing")
			return g.result(), nil
		}
		log.Warn("game stream closed, reconnecting", "err", err)
		if !sleepCtx(ctx, 2*time.Second) {
			return g.result(), nil
		}
	}
}

type handlerError struct{ err error }

func (e *handlerError) Error() string { return e.err.Error() }

func (g *Game) runStream(ctx context.Context) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines, errc := g.li.streamLines(sctx, gameStreamIdle, epGameStream, g.id)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if g.shouldLeave(ctx) {
				return errExitGame
			}
		case line, ok := <-lines:
			if !ok {
				return <-errc
			}
			if len(line) == 0 {
				continue
			}
			if err := g.handleLine(ctx, line); err != nil {
				if errors.Is(err, errExitGame) {
					return err
				}
				return &handlerError{err}
			}
			if g.over() {
				return nil
			}
		}
	}
}

func (g *Game) handleLine(ctx context.Context, line []byte) error {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return fmt.Errorf("bad game event %q: %w", line, err)
	}
	switch head.Type {
	case "gameFull":
		var full GameFull
		if err := json.Unmarshal(line, &full); err != nil {
			return err
		}
		if err := g.setup(ctx, full); err != nil {
			return err
		}
		return g.handleState(ctx, full.State)
	case "gameState":
		var st GameState
		if err := json.Unmarshal(line, &st); err != nil {
			return err
		}
		return g.handleState(ctx, st)
	case "chatLine":
		var c ChatLine
		if err := json.Unmarshal(line, &c); err != nil {
			return err
		}
		g.react(ctx, c)
	case "opponentGone":
		g.log.Debug("opponentGone", "line", string(line))
	}
	return nil
}

func (g *Game) setup(ctx context.Context, full GameFull) error {
	g.full = full
	g.isWhite = strings.EqualFold(full.White.ID, g.bot.profile.ID)
	g.me, g.opp = full.White, full.Black
	if !g.isWhite {
		g.me, g.opp = full.Black, full.White
	}
	if g.engine != nil {
		return nil
	}

	g.log.Info("game started", "url", g.url(), "perf", full.Perf.Name, "opponent", g.opp.String())
	if full.Variant.Key != "standard" {
		g.log.Error("only standard chess is supported, leaving game", "variant", full.Variant.Key)
		return errExitGame
	}

	eng, err := StartEngine(ctx, g.cfg.Engine, g.log)
	if err != nil {
		return fmt.Errorf("engine: %w", err)
	}
	g.engine = eng
	for name, value := range g.cfg.Engine.UCIOptions {
		if err := eng.SetOption(name, value); err != nil {
			return fmt.Errorf("engine: %w", err)
		}
	}
	if eng.HasOption("Ponder") {
		_ = eng.SetOption("Ponder", g.cfg.Engine.Ponder)
	}
	if eng.HasOption("UCI_Opponent") {
		_ = eng.SetOption("UCI_Opponent", g.opponentInfo())
	}
	if err := eng.NewGame(ctx); err != nil {
		return fmt.Errorf("engine: %w", err)
	}

	g.abortAt = time.Now().Add(time.Duration(g.cfg.AbortTime) * time.Second)
	g.terminateAt = time.Now().Add(g.clockInitial() + time.Duration(g.cfg.AbortTime)*time.Second + time.Minute)
	return nil
}

func (g *Game) opponentInfo() string {
	title := g.opp.Title
	if title == "" || title == "BOT" {
		title = "none"
	}
	rating := "none"
	if g.opp.Rating > 0 {
		rating = fmt.Sprint(g.opp.Rating)
	}
	kind := "human"
	if g.opp.IsBot() {
		kind = "computer"
	}
	return fmt.Sprintf("%s %s %s %s", title, rating, kind, g.opp.DisplayName())
}

func (g *Game) clockInitial() time.Duration {
	if g.full.Clock == nil {
		return 10 * 365 * 24 * time.Hour
	}
	return time.Duration(g.full.Clock.Initial+g.full.Clock.Increment) * time.Millisecond
}

func (g *Game) url() string {
	color := "black"
	if g.isWhite {
		color = "white"
	}
	return g.cfg.URL + g.id + "/" + color
}

func (g *Game) over() bool {
	return g.state.Status != "" && g.state.Status != "started" && g.state.Status != "created"
}

func (g *Game) moves() []string {
	return strings.Fields(g.state.Moves)
}

func (g *Game) abortable() bool {
	return len(g.moves()) < 2
}

func (g *Game) whiteToMove() bool {
	whiteStarts := true
	if f := strings.Fields(g.full.InitialFen); len(f) > 1 {
		whiteStarts = f[1] != "b"
	}
	return whiteStarts == (len(g.moves())%2 == 0)
}

func (g *Game) botToMove() bool {
	return g.isWhite == g.whiteToMove()
}

func (g *Game) handleState(ctx context.Context, st GameState) error {
	received := time.Now()
	g.state = st
	changed := g.lastMoves == nil || *g.lastMoves != st.Moves
	moves := st.Moves
	g.lastMoves = &moves
	if changed {
		g.evals = slices.DeleteFunc(g.evals, func(e evaluation) bool { return e.ply >= len(g.moves()) })
	}

	switch {
	case g.over():
		g.finish(ctx)
		return nil
	case g.botToMove() && changed:
		g.greet(ctx)
		if err := g.play(ctx, received); err != nil {
			return err
		}
	case !g.botToMove() && g.opponentWantsTakeback():
		accept := g.takebacks < g.cfg.MaxTakebacksAccepted
		if err := g.li.Takeback(ctx, g.id, accept); err != nil {
			g.log.Warn("takeback answer failed", "err", err)
		} else if accept {
			g.takebacks++
			g.log.Info("accepted takeback")
		} else {
			g.log.Info("declined takeback")
		}
	}

	if g.abortable() {
		g.abortAt = time.Now().Add(time.Duration(g.cfg.AbortTime) * time.Second)
	}
	clock, inc := st.Btime, st.Binc
	if g.whiteToMove() {
		clock, inc = st.Wtime, st.Winc
	}
	g.terminateAt = time.Now().Add(time.Duration(clock+inc)*time.Millisecond + time.Minute)
	return nil
}

func (g *Game) opponentWantsTakeback() bool {
	if g.isWhite {
		return g.state.Btakeback
	}
	return g.state.Wtakeback
}

func (g *Game) opponentOffersDraw() bool {
	if g.isWhite {
		return g.state.Bdraw
	}
	return g.state.Wdraw
}

func (g *Game) shouldLeave(ctx context.Context) bool {
	now := time.Now()
	if g.full.TournamentID == "" && g.abortable() && !g.abortAt.IsZero() && now.After(g.abortAt) {
		g.log.Info("aborting game for lack of activity")
		if err := g.li.Abort(ctx, g.id); err != nil {
			g.log.Warn("abort failed", "err", err)
		} else {
			g.aborted = true
		}
		return true
	}
	if !g.terminateAt.IsZero() && now.After(g.terminateAt) {
		g.log.Info("leaving game for lack of activity")
		if g.abortable() {
			_ = g.li.Abort(ctx, g.id)
		}
		return true
	}
	return false
}

func (g *Game) play(ctx context.Context, received time.Time) error {
	moves := g.moves()
	if move, book, ok := g.bot.book.Move(g.full.InitialFen, moves); ok {
		g.log.Info("book move", "move", move, "book", book)
		if err := g.engine.StopPondering(ctx); err != nil {
			return fmt.Errorf("engine: %w", err)
		}
		return g.sendMove(ctx, move, false)
	}
	g.log.Info("thinking", "move", len(moves)/2+1)

	res, err := g.engine.Search(ctx, g.full.InitialFen, moves, g.goArgs(received, len(moves), 0))
	if err != nil {
		return fmt.Errorf("engine search: %w", err)
	}

	if wait := g.fakeThinkTime(len(moves)) - time.Since(received); wait > 0 {
		sleepCtx(ctx, wait)
	}

	score := Score{IsMate: true, Mate: 1}
	if res.Info.Score != nil {
		score = *res.Info.Score
		g.evals = append(g.evals, evaluation{ply: len(moves), info: g.whitePerspective(res.Info)})
	}
	g.scores = append(g.scores, score.Value())
	g.logSearch(res)

	if !isMove(res.BestMove) {
		g.log.Error("engine returned no move", "bestmove", res.BestMove)
		return g.giveUp(ctx)
	}
	if g.shouldResign() && len(moves) >= 2 {
		g.log.Info("resigning")
		return g.li.Resign(ctx, g.id)
	}

	offerDraw := g.shouldOfferDraw()
	if offerDraw && g.opponentOffersDraw() {
		g.log.Info("accepting draw offer")
	}
	if g.cfg.Engine.Ponder && len(moves) >= 2 {
		if err := g.engine.Ponder(g.full.InitialFen, moves, res, g.ponderArgs(received, len(moves))); err != nil {
			return fmt.Errorf("engine ponder: %w", err)
		}
	}
	return g.sendMove(ctx, res.BestMove, offerDraw)
}

func (g *Game) sendMove(ctx context.Context, move string, offerDraw bool) error {
	if err := g.li.Move(ctx, g.id, move, offerDraw); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status < 500 {
			g.log.Error("lichess rejected move", "move", move, "err", err)
			return nil
		}
		return err
	}
	if d := g.cfg.RateLimitingDelay; d > 0 {
		sleepCtx(ctx, time.Duration(d)*time.Millisecond)
	}
	return nil
}

func (g *Game) giveUp(ctx context.Context) error {
	if g.abortable() {
		return g.li.Abort(ctx, g.id)
	}
	return g.li.Resign(ctx, g.id)
}

// ponderArgs returns the go arguments for the bot's next move. Its clock has
// lost the time used on the current move and gained the increment.
func (g *Game) ponderArgs(received time.Time, ply int) string {
	if g.isWhite {
		return g.goArgs(received, ply, g.state.Winc)
	}
	return g.goArgs(received, ply, g.state.Binc)
}

func (g *Game) goArgs(received time.Time, ply int, gained int64) string {
	gc := g.cfg.Engine.GoCommands
	var b strings.Builder
	movetime := gc.Movetime
	if ply < 2 {
		if movetime == 0 || movetime > int(firstMoveTime.Milliseconds()) {
			movetime = int(firstMoveTime.Milliseconds())
		}
	} else {
		overhead := time.Since(received).Milliseconds() + int64(g.cfg.MoveOverhead)
		wtime, btime := g.state.Wtime, g.state.Btime
		if g.isWhite {
			wtime = max(1, wtime-overhead+gained)
		} else {
			btime = max(1, btime-overhead+gained)
		}
		fmt.Fprintf(&b, "wtime %d btime %d winc %d binc %d", wtime, btime, g.state.Winc, g.state.Binc)
	}
	if movetime > 0 {
		fmt.Fprintf(&b, " movetime %d", movetime)
	}
	if gc.Depth > 0 {
		fmt.Fprintf(&b, " depth %d", gc.Depth)
	}
	if gc.Nodes > 0 {
		fmt.Fprintf(&b, " nodes %d", gc.Nodes)
	}
	return strings.TrimSpace(b.String())
}

func (g *Game) fakeThinkTime(ply int) time.Duration {
	if !g.cfg.FakeThinkTime || ply <= 9 {
		return 0
	}
	remaining := g.state.Btime
	if g.isWhite {
		remaining = g.state.Wtime
	}
	remaining = max(0, remaining-int64(g.cfg.MoveOverhead))
	ms := float64(remaining) * 0.025 * math.Pow(0.99, float64(ply-10))
	return time.Duration(ms) * time.Millisecond
}

func lastN(scores []int, n int) ([]int, bool) {
	if n <= 0 || len(scores) < n {
		return nil, false
	}
	return scores[len(scores)-n:], true
}

func (g *Game) shouldResign() bool {
	dr := g.cfg.Engine.DrawOrResign
	if !dr.ResignEnabled {
		return false
	}
	recent, ok := lastN(g.scores, dr.ResignMoves)
	if !ok {
		return false
	}
	for _, s := range recent {
		if s > dr.ResignScore {
			return false
		}
	}
	return true
}

func (g *Game) shouldOfferDraw() bool {
	dr := g.cfg.Engine.DrawOrResign
	if !dr.OfferDrawEnabled {
		return false
	}
	recent, ok := lastN(g.scores, dr.OfferDrawMoves)
	if !ok {
		return false
	}
	for _, s := range recent {
		if s > dr.OfferDrawScore || s < -dr.OfferDrawScore {
			return false
		}
	}
	return true
}

func (g *Game) logSearch(res SearchResult) {
	attrs := []any{"move", res.BestMove}
	if res.PonderMove != "" {
		attrs = append(attrs, "ponder", res.PonderMove)
	}
	for _, s := range g.stats(res.Info) {
		k, v, _ := strings.Cut(s, ": ")
		attrs = append(attrs, strings.ToLower(k), v)
	}
	g.log.Info("search done", attrs...)
}

func (g *Game) stats(info Info) []string {
	var out []string
	if info.Score != nil {
		score := g.whitePerspective(info).Score
		out = append(out, "Evaluation: "+score.String())
	}
	if len(info.WDL) == 3 {
		total := info.WDL[0] + info.WDL[1] + info.WDL[2]
		if total > 0 {
			out = append(out, fmt.Sprintf("Winrate: %.1f%%", float64(2*info.WDL[0]+info.WDL[1])/float64(2*total)*100))
		}
	}
	if info.Depth > 0 {
		out = append(out, fmt.Sprintf("Depth: %d", info.Depth))
	}
	if info.Nodes > 0 {
		out = append(out, "Nodes: "+humanNumber(info.Nodes))
	}
	if info.NPS > 0 {
		out = append(out, "Speed: "+humanNumber(info.NPS)+"nps")
	}
	if len(info.PV) > 0 {
		pv := info.PV
		if len(pv) > 6 {
			pv = pv[:6]
		}
		out = append(out, "PV: "+strings.Join(pv, " "))
	}
	return out
}

func (g *Game) whitePerspective(info Info) Info {
	if g.isWhite || info.Score == nil {
		return info
	}
	score := *info.Score
	score.CP = -score.CP
	score.Mate = -score.Mate
	info.Score = &score
	return info
}

func humanNumber(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1fG", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

var braceRe = regexp.MustCompile(`\{[^}]*\}`)

func (g *Game) expand(template string) string {
	fill := func(recap string) string {
		s := strings.NewReplacer(
			"{me}", g.me.DisplayName(),
			"{opponent}", g.opp.DisplayName(),
			"{recap}", recap,
		).Replace(template)
		return braceRe.ReplaceAllString(s, "")
	}
	room := maxChatLen - len(fill(""))
	return strings.TrimSpace(fill(recap(g.full.InitialFen, g.moves(), g.evals, g.outcome(), g.isWhite, room)))
}

func (g *Game) say(ctx context.Context, room, text string) {
	if text == "" {
		return
	}
	g.log.Info("chat", "room", room, "text", text)
	if err := g.li.Chat(ctx, g.id, room, text); err != nil {
		g.log.Warn("chat failed", "err", err)
	}
}

func (g *Game) greet(ctx context.Context) {
	if g.greeted || len(g.moves()) >= 2 {
		return
	}
	g.greeted = true
	version := versionLine(g.cfg.Release, g.engine.Name())
	g.say(ctx, "player", version)
	g.say(ctx, "spectator", version)
}

func (g *Game) outcome() string {
	switch {
	case g.state.Status == "aborted":
		return "aborted"
	case g.state.Winner != "white" && g.state.Winner != "black":
		return "draw"
	case (g.state.Winner == "white") == g.isWhite:
		return "win"
	}
	return "loss"
}

func (g *Game) finish(ctx context.Context) {
	if g.ended {
		return
	}
	g.ended = true
	if g.engine != nil {
		_ = g.engine.StopPondering(ctx)
	}
	g.log.Info("game over", "url", g.url(), "result", g.outcome(), "status", g.state.Status)
	g.say(ctx, "player", g.expand(g.cfg.Greeting.Goodbye))
	g.say(ctx, "spectator", g.expand(g.cfg.Greeting.GoodbyeSpectators))
}

func (g *Game) react(ctx context.Context, c ChatLine) {
	g.log.Info("chat received", "room", c.Room, "user", c.Username, "text", c.Text)
	if !strings.HasPrefix(c.Text, "!") {
		return
	}
	cmd := strings.ToLower(strings.TrimPrefix(c.Text, "!"))
	fromSelf := strings.EqualFold(c.Username, g.bot.profile.Username)
	switch {
	case cmd == "help" || cmd == "commands":
		g.say(ctx, c.Room, "Supported commands: !wait (wait a minute for my first move), !name, !version, !eval, !queue")
	case cmd == "wait" && g.abortable():
		g.abortAt = time.Now().Add(time.Minute)
		g.terminateAt = time.Now().Add(2 * time.Minute)
		g.say(ctx, c.Room, "Waiting 60 seconds...")
	case cmd == "name":
		g.say(ctx, c.Room, fmt.Sprintf("%s running %s (golichess)", g.me.DisplayName(), g.engine.Name()))
	case cmd == "version":
		g.say(ctx, c.Room, versionLine(g.cfg.Release, g.engine.Name()))
	case strings.HasPrefix(cmd, "eval") && (fromSelf || c.Room == "spectator"):
		g.say(ctx, c.Room, strings.Join(g.stats(g.engine.LastInfo()), ", "))
	case strings.HasPrefix(cmd, "eval"):
		g.say(ctx, c.Room, "I don't tell that to my opponent, sorry.")
	case cmd == "queue":
		names := g.bot.QueuedChallengers()
		if len(names) == 0 {
			g.say(ctx, c.Room, "No challenges queued.")
			return
		}
		for i := range names {
			names[i] = "@" + names[i]
		}
		g.say(ctx, c.Room, "Challenge queue: "+strings.Join(names, ", "))
	}
}
