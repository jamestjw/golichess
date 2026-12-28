package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	refusalsBeforeSkip = 3
	firstSkip          = 7 * 24 * time.Hour
	maxSkip            = 90 * 24 * time.Hour
	firstDeclineFilter = 24 * time.Hour
	maxDeclineFilter   = 30 * 24 * time.Hour
)

type opponentRecord struct {
	Accepted    int                       `json:"accepted"`
	Refused     int                       `json:"refused"`
	Streak      int                       `json:"streak"`
	LastRefusal string                    `json:"last_refusal,omitempty"`
	SkipUntil   time.Time                 `json:"skip_until,omitzero"`
	Declines    map[string]*declineFilter `json:"declines,omitempty"`
	NoShows     *declineFilter            `json:"no_shows,omitempty"`
}

type declineFilter struct {
	Count int       `json:"count"`
	Until time.Time `json:"until"`
}

func (d *declineFilter) extend(now time.Time) {
	d.Count++
	d.Until = now.Add(min(firstDeclineFilter<<min(d.Count-1, 5), maxDeclineFilter))
}

type opponentHistory struct {
	log       *slog.Logger
	path      string
	Opponents map[string]*opponentRecord `json:"opponents"`
}

func loadHistory(path string, log *slog.Logger) *opponentHistory {
	h := &opponentHistory{log: log, path: path, Opponents: map[string]*opponentRecord{}}
	if path == "" {
		return h
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return h
	}
	if err == nil {
		err = json.Unmarshal(data, h)
	}
	if err != nil {
		h.log.Warn("could not read the matchmaking history, starting a new one", "path", path, "err", err)
		h.Opponents = map[string]*opponentRecord{}
	}
	if h.Opponents == nil {
		h.Opponents = map[string]*opponentRecord{}
	}
	return h
}

func (h *opponentHistory) record(name string) *opponentRecord {
	key := strings.ToLower(name)
	r := h.Opponents[key]
	if r == nil {
		r = &opponentRecord{}
		h.Opponents[key] = r
	}
	return r
}

func (h *opponentHistory) skipped(name string, now time.Time) bool {
	r := h.Opponents[strings.ToLower(name)]
	return r != nil && now.Before(r.SkipUntil)
}

func (h *opponentHistory) avoided(name string, now time.Time) bool {
	r := h.Opponents[strings.ToLower(name)]
	return r != nil && r.NoShows != nil && now.Before(r.NoShows.Until)
}

func (h *opponentHistory) noShow(name string, now time.Time) {
	r := h.record(name)
	if r.NoShows == nil {
		r.NoShows = &declineFilter{}
	}
	r.NoShows.extend(now)
	h.log.Info("avoiding bot", "opponent", name, "reason", "it did not make its first move", "no_shows_in_a_row", r.NoShows.Count, "until", r.NoShows.Until.Format(time.DateTime))
	h.save()
}

func (h *opponentHistory) played(name string) {
	r := h.Opponents[strings.ToLower(name)]
	if r == nil || r.NoShows == nil {
		return
	}
	r.NoShows = nil
	h.save()
}

func (h *opponentHistory) filtered(name, aspect string, now time.Time) bool {
	r := h.Opponents[strings.ToLower(name)]
	if r == nil || r.Declines[aspect] == nil {
		return false
	}
	return now.Before(r.Declines[aspect].Until)
}

func (h *opponentHistory) declined(name, aspect, reason string, now time.Time) {
	r := h.record(name)
	if r.Declines == nil {
		r.Declines = map[string]*declineFilter{}
	}
	d := r.Declines[aspect]
	if d == nil {
		d = &declineFilter{}
		r.Declines[aspect] = d
	}
	d.extend(now)
	args := []any{"opponent", name, "reason", reason, "until", d.Until.Format(time.DateTime)}
	if aspect != "" {
		args = append(args, "only_for", aspect)
	}
	h.log.Info("not challenging bot", args...)
	h.save()
}

func (h *opponentHistory) countSkipped(now time.Time) int {
	n := 0
	for _, r := range h.Opponents {
		if now.Before(r.SkipUntil) {
			n++
		}
	}
	return n
}

func (h *opponentHistory) accepted(name string) {
	r := h.record(name)
	r.Accepted++
	r.Streak = 0
	r.SkipUntil = time.Time{}
	delete(r.Declines, "")
	h.save()
}

func (h *opponentHistory) refused(name, reason string, now time.Time) {
	r := h.record(name)
	r.Refused++
	r.Streak++
	r.LastRefusal = reason
	if r.Streak < refusalsBeforeSkip {
		h.log.Info("bot refused a challenge", "opponent", name, "reason", reason, "refusals_in_a_row", r.Streak, "skipped_after", refusalsBeforeSkip)
	} else {
		skip := min(firstSkip<<min(r.Streak-refusalsBeforeSkip, 4), maxSkip)
		r.SkipUntil = now.Add(skip)
		h.log.Info("not challenging bot", "opponent", name, "reason", fmt.Sprintf("%d refusals in a row, last %s", r.Streak, reason), "until", r.SkipUntil.Format(time.DateTime))
	}
	h.save()
}

func (h *opponentHistory) block(name, reason string, now time.Time) {
	r := h.record(name)
	r.Refused++
	r.Streak++
	r.LastRefusal = reason
	r.SkipUntil = now.Add(maxSkip)
	h.log.Info("not challenging bot", "opponent", name, "reason", reason, "until", r.SkipUntil.Format(time.DateTime))
	h.save()
}

func (h *opponentHistory) pause(name, reason string, until time.Time) {
	r := h.record(name)
	if until.After(r.SkipUntil) {
		r.SkipUntil = until
	}
	h.log.Info("not challenging bot", "opponent", name, "reason", reason, "until", r.SkipUntil.Format(time.DateTime))
	h.save()
}

func (h *opponentHistory) save() {
	if h.path == "" {
		return
	}
	data, err := json.MarshalIndent(h, "", "  ")
	if err == nil {
		err = writeFileAtomic(h.path, data)
	}
	if err != nil {
		h.log.Warn("could not save the matchmaking history", "path", h.path, "err", err)
	}
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
