package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const mateScore = 40000

type Score struct {
	CP     int
	Mate   int
	IsMate bool
}

func (s Score) Value() int {
	if !s.IsMate {
		return s.CP
	}
	if s.Mate > 0 {
		return mateScore - s.Mate
	}
	return -mateScore - s.Mate
}

func (s Score) String() string {
	if s.IsMate {
		return fmt.Sprintf("#%d", s.Mate)
	}
	return fmt.Sprintf("%+.2f", float64(s.CP)/100)
}

type Info struct {
	Depth    int
	SelDepth int
	Score    *Score
	WDL      []int
	Nodes    int64
	NPS      int64
	TimeMs   int64
	PV       []string
}

type SearchResult struct {
	BestMove   string
	PonderMove string
	Info       Info
}

type Engine struct {
	cfg     EngineConfig
	log     *slog.Logger
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan string
	exited  chan struct{}
	name    string
	options map[string]string

	mu   sync.Mutex
	info Info

	pondering   bool
	ponderMoves []string
}

func StartEngine(ctx context.Context, cfg EngineConfig, log *slog.Logger) (*Engine, error) {
	cmd := exec.Command(cfg.Path, cfg.Args...)
	cmd.Dir = cfg.WorkingDir
	if cfg.SilenceStderr {
		cmd.Stderr = io.Discard
	} else {
		cmd.Stderr = os.Stderr
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start engine: %w", err)
	}

	e := &Engine{
		cfg:     cfg,
		log:     log,
		cmd:     cmd,
		stdin:   stdin,
		lines:   make(chan string, 64),
		exited:  make(chan struct{}),
		options: map[string]string{},
	}
	go e.readLoop(stdout)
	go func() {
		_ = cmd.Wait()
		close(e.exited)
	}()

	if err := e.handshake(ctx); err != nil {
		e.kill()
		return nil, err
	}
	log.Debug("engine started", "name", e.name, "pid", cmd.Process.Pid)
	return e, nil
}

// readLoop consumes info lines itself so a pondering engine never blocks on
// a full stdout pipe while nobody is waiting for bestmove.
func (e *Engine) readLoop(stdout io.Reader) {
	defer close(e.lines)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "info ") {
			if e.cfg.Debug {
				e.log.Debug("engine <<", "line", line)
			}
			e.handleInfo(line)
			continue
		}
		e.log.Debug("engine <<", "line", line)
		e.lines <- line
	}
}

func (e *Engine) send(line string) error {
	if e.cfg.Debug || !strings.HasPrefix(line, "position ") {
		e.log.Debug("engine >>", "line", line)
	}
	_, err := io.WriteString(e.stdin, line+"\n")
	return err
}

func (e *Engine) waitFor(ctx context.Context, timeout time.Duration, prefix string) (string, error) {
	var deadline <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		deadline = t.C
	}
	for {
		select {
		case line, ok := <-e.lines:
			if !ok {
				return "", errors.New("engine exited")
			}
			if strings.HasPrefix(line, prefix) {
				return line, nil
			}
		case <-deadline:
			return "", fmt.Errorf("timed out waiting for %q from engine", prefix)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func (e *Engine) handshake(ctx context.Context) error {
	if err := e.send("uci"); err != nil {
		return err
	}
	deadline := time.After(30 * time.Second)
	for {
		var line string
		var ok bool
		select {
		case line, ok = <-e.lines:
			if !ok {
				return errors.New("engine exited during uci handshake")
			}
		case <-deadline:
			return errors.New("engine did not answer uciok within 30s")
		case <-ctx.Done():
			return ctx.Err()
		}
		switch {
		case line == "uciok":
			return nil
		case strings.HasPrefix(line, "id name "):
			e.name = strings.TrimPrefix(line, "id name ")
		case strings.HasPrefix(line, "option name "):
			rest := strings.TrimPrefix(line, "option name ")
			if i := strings.Index(rest, " type "); i >= 0 {
				rest = rest[:i]
			}
			e.options[strings.ToLower(rest)] = rest
		}
	}
}

func (e *Engine) Name() string {
	if e.name == "" {
		return "engine"
	}
	return e.name
}

func (e *Engine) HasOption(name string) bool {
	_, ok := e.options[strings.ToLower(name)]
	return ok
}

func (e *Engine) SetOption(name string, value any) error {
	canonical, ok := e.options[strings.ToLower(name)]
	if !ok {
		e.log.Warn("engine has no such option, skipping", "option", name)
		return nil
	}
	switch v := value.(type) {
	case nil:
		return e.send("setoption name " + canonical)
	case bool:
		return e.send(fmt.Sprintf("setoption name %s value %t", canonical, v))
	default:
		return e.send(fmt.Sprintf("setoption name %s value %v", canonical, v))
	}
}

func (e *Engine) NewGame(ctx context.Context) error {
	if err := e.send("ucinewgame"); err != nil {
		return err
	}
	return e.isReady(ctx)
}

func (e *Engine) isReady(ctx context.Context) error {
	if err := e.send("isready"); err != nil {
		return err
	}
	_, err := e.waitFor(ctx, 60*time.Second, "readyok")
	return err
}

func (e *Engine) handleInfo(line string) {
	f := strings.Fields(line)[1:]
	var info Info
	multipv := 1
	hasData := false
	for i := 0; i < len(f); i++ {
		next := func() string {
			if i+1 < len(f) {
				i++
				return f[i]
			}
			return ""
		}
		switch f[i] {
		case "depth":
			info.Depth, _ = strconv.Atoi(next())
			hasData = true
		case "seldepth":
			info.SelDepth, _ = strconv.Atoi(next())
		case "multipv":
			multipv, _ = strconv.Atoi(next())
		case "nodes":
			info.Nodes, _ = strconv.ParseInt(next(), 10, 64)
		case "nps":
			info.NPS, _ = strconv.ParseInt(next(), 10, 64)
		case "time":
			info.TimeMs, _ = strconv.ParseInt(next(), 10, 64)
		case "score":
			kind := next()
			n, _ := strconv.Atoi(next())
			s := Score{}
			if kind == "mate" {
				s.IsMate, s.Mate = true, n
			} else {
				s.CP = n
			}
			info.Score = &s
		case "wdl":
			w, _ := strconv.Atoi(next())
			d, _ := strconv.Atoi(next())
			l, _ := strconv.Atoi(next())
			info.WDL = []int{w, d, l}
		case "pv":
			info.PV = slices.Clone(f[i+1:])
			i = len(f)
		case "string", "currmove", "currline", "refutation":
			i = len(f)
		}
	}
	if !hasData || multipv != 1 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if info.Score == nil {
		info.Score = e.info.Score
		info.WDL = e.info.WDL
	}
	if info.PV == nil {
		info.PV = e.info.PV
	}
	e.info = info
}

func (e *Engine) LastInfo() Info {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.info
}

func (e *Engine) resetInfo() {
	e.mu.Lock()
	e.info = Info{}
	e.mu.Unlock()
}

func positionCommand(initialFEN string, moves []string) string {
	var b strings.Builder
	if initialFEN == "" || initialFEN == "startpos" {
		b.WriteString("position startpos")
	} else {
		b.WriteString("position fen " + initialFEN)
	}
	if len(moves) > 0 {
		b.WriteString(" moves " + strings.Join(moves, " "))
	}
	return b.String()
}

func (e *Engine) waitBestMove(ctx context.Context) (SearchResult, error) {
	line, err := e.waitFor(ctx, 0, "bestmove")
	if err != nil {
		return SearchResult{}, err
	}
	f := strings.Fields(line)
	res := SearchResult{Info: e.LastInfo()}
	if len(f) > 1 {
		res.BestMove = f[1]
	}
	if len(f) > 3 && f[2] == "ponder" {
		res.PonderMove = f[3]
	}
	return res, nil
}

// Search returns the engine's move. goArgs are the arguments of the UCI go
// command. If the engine is pondering on moves, Search sends ponderhit instead.
func (e *Engine) Search(ctx context.Context, initialFEN string, moves []string, goArgs string) (SearchResult, error) {
	var res SearchResult
	var err error
	if e.pondering && slices.Equal(e.ponderMoves, moves) {
		e.log.Debug("ponderhit")
		e.pondering = false
		if err = e.send("ponderhit"); err != nil {
			return res, err
		}
		res, err = e.waitBestMove(ctx)
	} else {
		if err = e.StopPondering(ctx); err != nil {
			return res, err
		}
		e.resetInfo()
		if err = e.send(positionCommand(initialFEN, moves)); err != nil {
			return res, err
		}
		if err = e.send("go " + goArgs); err != nil {
			return res, err
		}
		res, err = e.waitBestMove(ctx)
	}
	return res, err
}

// Ponder starts thinking on the reply that the engine expects to its move res.
// moves are the moves before res.
func (e *Engine) Ponder(initialFEN string, moves []string, res SearchResult, goArgs string) error {
	if res.PonderMove == "" || !isMove(res.BestMove) {
		return nil
	}
	ponderMoves := append(slices.Clone(moves), res.BestMove, res.PonderMove)
	e.resetInfo()
	if err := e.send(positionCommand(initialFEN, ponderMoves)); err != nil {
		return err
	}
	if err := e.send("go ponder " + goArgs); err != nil {
		return err
	}
	e.pondering = true
	e.ponderMoves = ponderMoves
	return nil
}

func (e *Engine) StopPondering(ctx context.Context) error {
	if !e.pondering {
		return nil
	}
	e.pondering = false
	if err := e.send("stop"); err != nil {
		return err
	}
	_, err := e.waitFor(ctx, 10*time.Second, "bestmove")
	return err
}

func (e *Engine) Quit() {
	if e == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = e.StopPondering(ctx)
	_ = e.send("quit")
	select {
	case <-e.exited:
	case <-time.After(5 * time.Second):
		e.log.Warn("engine did not quit, killing it")
		e.kill()
	}
}

func (e *Engine) kill() {
	_ = e.cmd.Process.Kill()
	<-e.exited
}

func isMove(m string) bool {
	return m != "" && m != "(none)" && m != "0000"
}
