package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	epProfile     = "api/account"
	epPlaying     = "api/account/playing"
	epEventStream = "api/stream/event"
	epGameStream  = "api/bot/game/stream/%s"
	epMove        = "api/bot/game/%s/move/%s"
	epTakeback    = "api/bot/game/%s/takeback/%s"
	epChat        = "api/bot/game/%s/chat"
	epAbort       = "api/bot/game/%s/abort"
	epResign      = "api/bot/game/%s/resign"
	epAccept      = "api/challenge/%s/accept"
	epDecline     = "api/challenge/%s/decline"
	epUpgrade     = "api/bot/account/upgrade"
	epStatus      = "api/users/status"
	epTokenTest   = "api/token/test"
	epOnlineBots  = "api/bot/online"
	epChallenge   = "api/challenge/%s"
	epCancel      = "api/challenge/%s/cancel"
	epPublicData  = "api/user/%s"
	epJoinTeam    = "team/%s/join"
	epTeamArenas  = "api/team/%s/arena"
	epArena       = "api/tournament/%s"
	epArenaJoin   = "api/tournament/%s/join"
	epArenaLeave  = "api/tournament/%s/withdraw"

	maxChatLen = 140
)

type APIError struct {
	Endpoint string
	Status   int
	Body     string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: HTTP %d: %s", e.Endpoint, e.Status, strings.TrimSpace(e.Body))
}

type RateLimitedError struct {
	Endpoint string
	Wait     time.Duration
}

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("%s is rate limited for another %s", e.Endpoint, e.Wait.Round(time.Second))
}

func isStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == status
}

type Client struct {
	log       *slog.Logger
	base      *url.URL
	token     string
	scopes    []string
	http      *http.Client
	stream    *http.Client
	mu        sync.Mutex
	userAgent string
	limits    map[string]time.Time
}

type request struct {
	method      string
	endpoint    string
	args        []string
	query       url.Values
	body        []byte
	contentType string
}

func NewClient(baseURL, token string) (*Client, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	return &Client{
		log:       slog.Default(),
		base:      base,
		token:     token,
		http:      &http.Client{Timeout: 10 * time.Second},
		stream:    &http.Client{},
		userAgent: "golichess user:?",
		limits:    map[string]time.Time{},
	}, nil
}

func (c *Client) setUsername(name string) {
	c.mu.Lock()
	c.userAgent = "golichess user:" + name
	c.mu.Unlock()
}

func (c *Client) rateLimitLeft(endpoint string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Until(c.limits[endpoint])
}

func (c *Client) setRateLimit(endpoint string, d time.Duration) {
	c.log.Warn("rate limited", "endpoint", endpoint, "wait", d)
	c.mu.Lock()
	c.limits[endpoint] = time.Now().Add(d)
	c.mu.Unlock()
}

func (c *Client) buildRequest(ctx context.Context, r request) (*http.Request, error) {
	args := make([]any, len(r.args))
	for i, a := range r.args {
		args[i] = url.PathEscape(a)
	}
	path := r.endpoint
	if len(args) > 0 {
		path = fmt.Sprintf(r.endpoint, args...)
	}
	u := c.base.ResolveReference(&url.URL{Path: path})
	u.RawQuery = r.query.Encode()

	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, u.String(), body)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	req.Header.Set("User-Agent", c.userAgent)
	c.mu.Unlock()
	req.Header.Set("Authorization", "Bearer "+c.token)
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	return req, nil
}

func (c *Client) roundTrip(ctx context.Context, hc *http.Client, r request) (*http.Response, error) {
	if left := c.rateLimitLeft(r.endpoint); left > 0 {
		return nil, &RateLimitedError{Endpoint: r.endpoint, Wait: left}
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		resp, err := c.roundTripOnce(ctx, hc, r)
		if err == nil {
			return resp, nil
		}
		var apiErr *APIError
		retryable := !errors.As(err, &apiErr) || apiErr.Status >= 500
		var rl *RateLimitedError
		if errors.As(err, &rl) {
			retryable = false
		}
		if !retryable || ctx.Err() != nil || time.Now().After(deadline) {
			return nil, err
		}
		c.log.Debug("retrying request", "endpoint", r.endpoint, "err", err)
		if !sleepCtx(ctx, 100*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
}

func (c *Client) roundTripOnce(ctx context.Context, hc *http.Client, r request) (*http.Response, error) {
	req, err := c.buildRequest(ctx, r)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		wait := time.Minute
		if r.endpoint == epMove {
			wait = time.Second
		}
		c.setRateLimit(r.endpoint, wait)
		return nil, &RateLimitedError{Endpoint: r.endpoint, Wait: wait}
	}
	return nil, &APIError{Endpoint: r.endpoint, Status: resp.StatusCode, Body: string(body)}
}

func (c *Client) do(ctx context.Context, r request, out any) error {
	resp, err := c.roundTrip(ctx, c.http, r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) post(ctx context.Context, endpoint string, args ...string) error {
	return c.do(ctx, request{method: http.MethodPost, endpoint: endpoint, args: args}, nil)
}

func form(values url.Values) ([]byte, string) {
	return []byte(values.Encode()), "application/x-www-form-urlencoded"
}

type Perf struct {
	Rating int  `json:"rating"`
	Prov   bool `json:"prov"`
}

type Profile struct {
	ID       string          `json:"id"`
	Username string          `json:"username"`
	Title    string          `json:"title"`
	Perfs    map[string]Perf `json:"perfs"`
}

func (c *Client) CheckToken(ctx context.Context) error {
	var resp map[string]*struct {
		Scopes string `json:"scopes"`
	}
	err := c.do(ctx, request{
		method:      http.MethodPost,
		endpoint:    epTokenTest,
		body:        []byte(c.token),
		contentType: "text/plain",
	}, &resp)
	if err != nil {
		return fmt.Errorf("token test: %w", err)
	}
	info := resp[c.token]
	if info == nil {
		return errors.New("lichess does not recognise the token; check that it was copied correctly")
	}
	c.scopes = strings.Split(info.Scopes, ",")
	if slices.Contains(c.scopes, "bot:play") {
		return nil
	}
	return fmt.Errorf("token needs the bot:play scope, it has %q", info.Scopes)
}

func (c *Client) Profile(ctx context.Context) (*Profile, error) {
	var p Profile
	if err := c.do(ctx, request{method: http.MethodGet, endpoint: epProfile}, &p); err != nil {
		return nil, err
	}
	c.setUsername(p.Username)
	return &p, nil
}

func (c *Client) UpgradeToBot(ctx context.Context) error {
	return c.post(ctx, epUpgrade)
}

type OngoingGame struct {
	GameID   string `json:"gameId"`
	Speed    string `json:"speed"`
	IsMyTurn bool   `json:"isMyTurn"`
	Opponent struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"opponent"`
}

func (c *Client) OngoingGames(ctx context.Context) ([]OngoingGame, error) {
	var resp struct {
		NowPlaying []OngoingGame `json:"nowPlaying"`
	}
	err := c.do(ctx, request{method: http.MethodGet, endpoint: epPlaying}, &resp)
	return resp.NowPlaying, err
}

func (c *Client) IsGameOngoing(ctx context.Context, gameID string) bool {
	games, err := c.OngoingGames(ctx)
	if err != nil {
		return true
	}
	for _, g := range games {
		if g.GameID == gameID {
			return true
		}
	}
	return false
}

func (c *Client) IsOnline(ctx context.Context, userID string) (bool, error) {
	var resp []struct {
		Online bool `json:"online"`
	}
	err := c.do(ctx, request{method: http.MethodGet, endpoint: epStatus, query: url.Values{"ids": {userID}}}, &resp)
	if err != nil {
		return false, err
	}
	return len(resp) > 0 && resp[0].Online, nil
}

func (c *Client) Move(ctx context.Context, gameID, move string, offerDraw bool) error {
	r := request{
		method:   http.MethodPost,
		endpoint: epMove,
		args:     []string{gameID, move},
		query:    url.Values{"offeringDraw": {fmt.Sprint(offerDraw)}},
	}
	for attempt := 0; ; attempt++ {
		err := c.do(ctx, r, nil)
		var rl *RateLimitedError
		if !errors.As(err, &rl) || attempt >= 5 {
			return err
		}
		if !sleepCtx(ctx, rl.Wait) {
			return ctx.Err()
		}
	}
}

func (c *Client) Takeback(ctx context.Context, gameID string, accept bool) error {
	answer := "no"
	if accept {
		answer = "yes"
	}
	return c.post(ctx, epTakeback, gameID, answer)
}

func (c *Client) Chat(ctx context.Context, gameID, room, text string) error {
	if len(text) > maxChatLen {
		c.log.Warn("chat message too long", "length", len(text), "max", maxChatLen)
	}
	body, ct := form(url.Values{"room": {room}, "text": {text}})
	return c.do(ctx, request{method: http.MethodPost, endpoint: epChat, args: []string{gameID}, body: body, contentType: ct}, nil)
}

func (c *Client) Abort(ctx context.Context, gameID string) error {
	return c.post(ctx, epAbort, gameID)
}

func (c *Client) Resign(ctx context.Context, gameID string) error {
	return c.post(ctx, epResign, gameID)
}

func (c *Client) AcceptChallenge(ctx context.Context, id string) error {
	return c.post(ctx, epAccept, id)
}

func (c *Client) DeclineChallenge(ctx context.Context, id, reason string) error {
	body, ct := form(url.Values{"reason": {reason}})
	return c.do(ctx, request{method: http.MethodPost, endpoint: epDecline, args: []string{id}, body: body, contentType: ct}, nil)
}

type OnlineBot struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Perfs    map[string]struct {
		Rating int  `json:"rating"`
		Games  int  `json:"games"`
		Prov   bool `json:"prov"`
	} `json:"perfs"`
}

func (c *Client) OnlineBots(ctx context.Context) ([]OnlineBot, error) {
	resp, err := c.roundTrip(ctx, c.http, request{method: http.MethodGet, endpoint: epOnlineBots, query: url.Values{"nb": {"512"}}})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var bots []OnlineBot
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var bot OnlineBot
		if err := json.Unmarshal(line, &bot); err != nil {
			return nil, fmt.Errorf("online bots: %w", err)
		}
		bots = append(bots, bot)
	}
	return bots, sc.Err()
}

func (c *Client) IsBlocking(ctx context.Context, username string) (bool, error) {
	var resp struct {
		Blocking bool `json:"blocking"`
	}
	err := c.do(ctx, request{method: http.MethodGet, endpoint: epPublicData, args: []string{username}}, &resp)
	return resp.Blocking, err
}

type ChallengeRefusedError struct {
	Status        int
	Body          string
	RateLimitKey  string
	RateLimitWait time.Duration
}

func (e *ChallengeRefusedError) Error() string {
	return fmt.Sprintf("challenge refused: HTTP %d: %s", e.Status, strings.TrimSpace(e.Body))
}

func (e *ChallengeRefusedError) DailyLimit() bool {
	return e.RateLimitKey == "bot.vsBot.day"
}

// CreateChallenge skips roundTrip because a refused challenge carries a
// rate-limit body that roundTrip's generic 429 handling would throw away.
func (c *Client) CreateChallenge(ctx context.Context, username string, rated bool, limit, increment int) (string, error) {
	if left := c.rateLimitLeft(epChallenge); left > 0 {
		return "", &RateLimitedError{Endpoint: epChallenge, Wait: left}
	}
	body, ct := form(url.Values{
		"rated":           {fmt.Sprint(rated)},
		"clock.limit":     {fmt.Sprint(limit)},
		"clock.increment": {fmt.Sprint(increment)},
		"variant":         {"standard"},
		"color":           {"random"},
	})
	req, err := c.buildRequest(ctx, request{method: http.MethodPost, endpoint: epChallenge, args: []string{username}, body: body, contentType: ct})
	if err != nil {
		return "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))

	var parsed struct {
		ID        string `json:"id"`
		Challenge *struct {
			ID string `json:"id"`
		} `json:"challenge"`
		Ratelimit *struct {
			Key     string  `json:"key"`
			Seconds float64 `json:"seconds"`
		} `json:"ratelimit"`
	}
	_ = json.Unmarshal(data, &parsed)
	if resp.StatusCode < 300 {
		if parsed.ID != "" {
			return parsed.ID, nil
		}
		if parsed.Challenge != nil && parsed.Challenge.ID != "" {
			return parsed.Challenge.ID, nil
		}
	}
	refused := &ChallengeRefusedError{Status: resp.StatusCode, Body: string(data)}
	if parsed.Ratelimit != nil {
		refused.RateLimitKey = parsed.Ratelimit.Key
		refused.RateLimitWait = time.Duration(parsed.Ratelimit.Seconds * float64(time.Second))
	}
	return "", refused
}

func (c *Client) CancelChallenge(ctx context.Context, id string) error {
	return c.post(ctx, epCancel, id)
}

func (c *Client) openStream(ctx context.Context, endpoint string, args ...string) (io.ReadCloser, error) {
	resp, err := c.roundTrip(ctx, c.stream, request{method: http.MethodGet, endpoint: endpoint, args: args})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// streamLines delivers each NDJSON line (empty for keep-alives) until the
// stream ends. Lichess sends a keep-alive every few seconds, so a stream that
// is silent for idleTimeout is treated as dead.
func (c *Client) streamLines(ctx context.Context, idleTimeout time.Duration, endpoint string, args ...string) (<-chan []byte, <-chan error) {
	lines := make(chan []byte)
	errc := make(chan error, 1)
	go func() {
		defer close(lines)
		sctx, cancel := context.WithCancel(ctx)
		defer cancel()
		body, err := c.openStream(sctx, endpoint, args...)
		if err != nil {
			errc <- err
			return
		}
		defer body.Close()

		idle := time.AfterFunc(idleTimeout, cancel)
		defer idle.Stop()
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			idle.Stop()
			line := bytes.Clone(bytes.TrimSpace(sc.Bytes()))
			select {
			case lines <- line:
			case <-ctx.Done():
				errc <- ctx.Err()
				return
			}
			idle.Reset(idleTimeout)
		}
		switch {
		case ctx.Err() != nil:
			errc <- ctx.Err()
		case sctx.Err() != nil:
			errc <- fmt.Errorf("%s: no data for %s", endpoint, idleTimeout)
		case sc.Err() != nil:
			errc <- sc.Err()
		default:
			errc <- io.EOF
		}
	}()
	return lines, errc
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c *Client) HasScope(scope string) bool {
	return slices.Contains(c.scopes, scope)
}

func (c *Client) JoinTeam(ctx context.Context, team string) error {
	return c.post(ctx, epJoinTeam, team)
}

func (c *Client) TeamArenas(ctx context.Context, team, status string) ([]*Arena, error) {
	resp, err := c.roundTrip(ctx, c.http, request{method: http.MethodGet, endpoint: epTeamArenas, args: []string{team}, query: url.Values{"status": {status}}})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var arenas []*Arena
	dec := json.NewDecoder(resp.Body)
	for dec.More() {
		var a Arena
		if err := dec.Decode(&a); err != nil {
			return nil, fmt.Errorf("team tournaments: %w", err)
		}
		arenas = append(arenas, &a)
	}
	return arenas, nil
}

func (c *Client) Arena(ctx context.Context, id string) (*Arena, error) {
	var a struct {
		Arena
		StartsAt string `json:"startsAt"`
	}
	if err := c.do(ctx, request{method: http.MethodGet, endpoint: epArena, args: []string{id}}, &a); err != nil {
		return nil, err
	}
	return &a.Arena, nil
}

func (c *Client) JoinArena(ctx context.Context, id string) error {
	return c.post(ctx, epArenaJoin, id)
}

func (c *Client) WithdrawArena(ctx context.Context, id string) error {
	return c.post(ctx, epArenaLeave, id)
}
