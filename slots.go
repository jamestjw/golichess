package main

import (
	"slices"
	"sync"
)

type GameSlots struct {
	mu      sync.Mutex
	max     int
	used    map[string]int
	waiting []string
	wake    map[string]chan struct{}
}

func NewGameSlots(limit int) *GameSlots {
	return &GameSlots{max: limit, used: map[string]int{}, wake: map[string]chan struct{}{}}
}

func (s *GameSlots) Wake(account string) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wake[account] == nil {
		s.wake[account] = make(chan struct{}, 1)
	}
	return s.wake[account]
}

func (s *GameSlots) free() int {
	n := s.max
	for _, used := range s.used {
		n -= used
	}
	return n
}

func (s *GameSlots) Acquire(account string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	pos := slices.Index(s.waiting, account)
	ahead := pos
	if pos < 0 {
		ahead = len(s.waiting)
	}
	if s.max > 0 && s.free() <= ahead {
		if pos < 0 {
			s.waiting = append(s.waiting, account)
		}
		return false
	}
	s.used[account]++
	s.leave(account)
	return true
}

// Settle can exceed the limit, because Lichess can start a game that the bot
// did not reserve a slot for, such as one still running after a restart.
func (s *GameSlots) Settle(account string, used int, waiting bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used[account] = used
	if !waiting {
		s.leave(account)
	}
	for _, next := range s.waiting[:max(0, min(s.free(), len(s.waiting)))] {
		select {
		case s.wake[next] <- struct{}{}:
		default:
		}
	}
}

func (s *GameSlots) leave(account string) {
	s.waiting = slices.DeleteFunc(s.waiting, func(a string) bool { return a == account })
}
