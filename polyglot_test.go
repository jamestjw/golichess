package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolyglotKeys(t *testing.T) {
	cases := []struct {
		moves string
		key   uint64
	}{
		{"", 0x463b96181691fc9c},
		{"e2e4", 0x823c9b50fd114196},
		{"e2e4 d7d5", 0x0756b94461c50fb0},
		{"e2e4 d7d5 e4e5", 0x662fafb965db29d4},
		{"e2e4 d7d5 e4e5 f7f5", 0x22a48b5a8e47ff78},
		{"e2e4 d7d5 e4e5 f7f5 e1e2", 0x652a607ca3f242c1},
		{"e2e4 d7d5 e4e5 f7f5 e1e2 e8f7", 0x00fdd303c946bdd9},
		{"a2a4 b7b5 h2h4 b5b4 c2c4", 0x3c8123ea7b067637},
		{"a2a4 b7b5 h2h4 b5b4 c2c4 b4c3 a1a3", 0x5c3f9b829b279560},
	}
	for _, c := range cases {
		p, err := ParseFEN("startpos")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range strings.Fields(c.moves) {
			if err := p.Play(m); err != nil {
				t.Fatal(err)
			}
		}
		if got := p.Key(); got != c.key {
			t.Errorf("%q: key %016x, want %016x", c.moves, got, c.key)
		}
	}
}

func TestPolyglotKeyFromFEN(t *testing.T) {
	p, err := ParseFEN("rnbqkbnr/p1pppppp/8/8/PpP4P/8/1P1PPPP1/RNBQKBNR b KQkq c3 0 3")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Key(); got != 0x3c8123ea7b067637 {
		t.Errorf("key %016x", got)
	}
}

func TestCastlingAndEnPassantMoves(t *testing.T) {
	p, _ := ParseFEN("r3k2r/8/8/3pP3/8/8/8/R3K2R w KQkq d6 0 1")
	for _, m := range []string{"e5d6", "e8c8", "e1g1"} {
		if err := p.Play(m); err != nil {
			t.Fatal(err)
		}
	}
	want, _ := ParseFEN("2kr3r/8/3P4/8/8/8/8/R4RK1 b - - 0 1")
	want.white = false
	if p.board != want.board || p.castling != want.castling || p.white {
		t.Errorf("board mismatch")
	}
}

func encodeMove(from, to string, promo int) uint16 {
	f, _ := parseSquare(from)
	tt, _ := parseSquare(to)
	return uint16(promo<<12 | f<<6 | tt)
}

func writeBook(t *testing.T, entries []bookEntry) string {
	t.Helper()
	var data []byte
	for _, e := range entries {
		var b [16]byte
		binary.BigEndian.PutUint64(b[:], e.key)
		binary.BigEndian.PutUint16(b[8:], e.move)
		binary.BigEndian.PutUint16(b[10:], e.weight)
		data = append(data, b[:]...)
	}
	path := filepath.Join(t.TempDir(), "book.bin")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpeningBook(t *testing.T) {
	start, _ := ParseFEN("startpos")
	castle, _ := ParseFEN("r3k2r/8/8/8/8/8/8/R3K2R w KQkq - 0 1")
	path := writeBook(t, []bookEntry{
		{key: castle.Key(), move: encodeMove("e1", "h1", 0), weight: 10},
		{key: start.Key(), move: encodeMove("e2", "e4", 0), weight: 5},
		{key: start.Key(), move: encodeMove("d2", "d4", 0), weight: 20},
		{key: start.Key(), move: encodeMove("g1", "f3", 0), weight: 0},
	})
	ob, err := LoadOpeningBook(PolyglotConfig{Enabled: true, Books: []string{path}, MaxDepth: 2, Selection: "best_move", MinWeight: 1})
	if err != nil {
		t.Fatal(err)
	}

	if m, _, ok := ob.Move("startpos", nil); !ok || m != "d2d4" {
		t.Errorf("best move = %q, %v", m, ok)
	}
	if m, _, ok := ob.Move("r3k2r/8/8/8/8/8/8/R3K2R w KQkq - 0 1", nil); !ok || m != "e1g1" {
		t.Errorf("castling = %q, %v", m, ok)
	}
	if _, _, ok := ob.Move("startpos", []string{"e2e4"}); ok {
		t.Error("unknown position should miss")
	}
	if _, _, ok := ob.Move("startpos", []string{"e2e4", "e7e5", "g1f3", "b8c6"}); ok {
		t.Error("should stop past max_depth")
	}

	ob.cfg.Selection = "weighted_random"
	seen := map[string]bool{}
	for range 200 {
		m, _, _ := ob.Move("startpos", nil)
		seen[m] = true
	}
	if !seen["e2e4"] || !seen["d2d4"] || seen["g1f3"] {
		t.Errorf("weighted picks = %v", seen)
	}

	var nilBook *OpeningBook
	if _, _, ok := nilBook.Move("startpos", nil); ok {
		t.Error("disabled book should miss")
	}
}
