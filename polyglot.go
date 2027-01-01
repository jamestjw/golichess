package main

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
)

const startFEN = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"

type Position struct {
	board    [64]byte
	white    bool
	castling [4]bool
	epSquare int
}

const (
	castleWK = iota
	castleWQ
	castleBK
	castleBQ
)

func ParseFEN(fen string) (*Position, error) {
	if fen == "" || fen == "startpos" {
		fen = startFEN
	}
	f := strings.Fields(fen)
	if len(f) < 4 {
		return nil, fmt.Errorf("fen %q: too few fields", fen)
	}
	p := &Position{epSquare: -1}
	ranks := strings.Split(f[0], "/")
	if len(ranks) != 8 {
		return nil, fmt.Errorf("fen %q: need 8 ranks", fen)
	}
	for i, r := range ranks {
		file := 0
		for _, c := range r {
			switch {
			case c >= '1' && c <= '8':
				file += int(c - '0')
			case strings.ContainsRune("pnbrqkPNBRQK", c):
				if file > 7 {
					return nil, fmt.Errorf("fen %q: rank too long", fen)
				}
				p.board[(7-i)*8+file] = byte(c)
				file++
			default:
				return nil, fmt.Errorf("fen %q: bad piece %q", fen, c)
			}
		}
		if file != 8 {
			return nil, fmt.Errorf("fen %q: rank has %d files", fen, file)
		}
	}
	p.white = f[1] == "w"
	for _, c := range f[2] {
		switch c {
		case 'K':
			p.castling[castleWK] = true
		case 'Q':
			p.castling[castleWQ] = true
		case 'k':
			p.castling[castleBK] = true
		case 'q':
			p.castling[castleBQ] = true
		}
	}
	if f[3] != "-" {
		sq, err := parseSquare(f[3])
		if err != nil {
			return nil, fmt.Errorf("fen %q: %w", fen, err)
		}
		p.epSquare = sq
	}
	return p, nil
}

func parseSquare(s string) (int, error) {
	if len(s) != 2 || s[0] < 'a' || s[0] > 'h' || s[1] < '1' || s[1] > '8' {
		return 0, fmt.Errorf("bad square %q", s)
	}
	return int(s[1]-'1')*8 + int(s[0]-'a'), nil
}

func squareName(sq int) string {
	return string([]byte{byte('a' + sq%8), byte('1' + sq/8)})
}

func isWhitePiece(c byte) bool { return c >= 'A' && c <= 'Z' }

func lower(c byte) byte { return c | 0x20 }

func (p *Position) own(c byte) bool { return c != 0 && isWhitePiece(c) == p.white }

func (p *Position) Play(uci string) error {
	if len(uci) < 4 || len(uci) > 5 {
		return fmt.Errorf("bad move %q", uci)
	}
	from, err := parseSquare(uci[:2])
	if err != nil {
		return err
	}
	to, err := parseSquare(uci[2:4])
	if err != nil {
		return err
	}
	piece := p.board[from]
	if !p.own(piece) {
		return fmt.Errorf("move %q: no piece of the side to move on %s", uci, uci[:2])
	}

	switch lower(piece) {
	case 'k':
		if d := to - from; d == 2 || d == -2 {
			rookFrom, rookTo := from+3, from+1
			if d < 0 {
				rookFrom, rookTo = from-4, from-1
			}
			p.board[rookTo], p.board[rookFrom] = p.board[rookFrom], 0
		}
	case 'p':
		if to == p.epSquare && from%8 != to%8 && p.board[to] == 0 {
			if p.white {
				p.board[to-8] = 0
			} else {
				p.board[to+8] = 0
			}
		}
	}

	p.board[to], p.board[from] = piece, 0
	if len(uci) == 5 {
		promo := uci[4]
		if !strings.ContainsRune("nbrq", rune(promo)) {
			return fmt.Errorf("bad promotion in %q", uci)
		}
		if p.white {
			promo -= 'a' - 'A'
		}
		p.board[to] = promo
	}

	p.epSquare = -1
	if lower(piece) == 'p' && (to-from == 16 || from-to == 16) {
		p.epSquare = (from + to) / 2
	}
	for _, sq := range []int{from, to} {
		switch sq {
		case 0:
			p.castling[castleWQ] = false
		case 7:
			p.castling[castleWK] = false
		case 4:
			p.castling[castleWK], p.castling[castleWQ] = false, false
		case 56:
			p.castling[castleBQ] = false
		case 63:
			p.castling[castleBK] = false
		case 60:
			p.castling[castleBK], p.castling[castleBQ] = false, false
		}
	}
	p.white = !p.white
	return nil
}

func replay(initialFEN string, moves []string) (*Position, error) {
	p, err := ParseFEN(initialFEN)
	if err != nil {
		return nil, err
	}
	for _, m := range moves {
		if err := p.Play(m); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *Position) Describe(uci string) (string, error) {
	next := *p
	if err := next.Play(uci); err != nil {
		return "", err
	}
	from, _ := parseSquare(uci[:2])
	to, _ := parseSquare(uci[2:4])
	piece := lower(p.board[from])
	if piece == 'k' {
		switch to - from {
		case 2:
			return "O-O", nil
		case -2:
			return "O-O-O", nil
		}
	}
	name, capture, promotion := strings.ToUpper(string(piece)), "", ""
	if p.board[to] != 0 || (piece == 'p' && from%8 != to%8) {
		capture = "x"
	}
	if piece == 'p' {
		name = ""
		if capture != "" {
			name = uci[:1]
		}
	}
	if len(uci) == 5 {
		promotion = "=" + strings.ToUpper(uci[4:])
	}
	return name + capture + uci[2:4] + promotion, nil
}

func (p *Position) Key() uint64 {
	var key uint64
	for sq, c := range p.board {
		if c == 0 {
			continue
		}
		kind := 2 * strings.IndexByte("pnbrqk", lower(c))
		if isWhitePiece(c) {
			kind++
		}
		key ^= polyglotRandom[64*kind+sq]
	}
	for i, ok := range p.castling {
		if ok {
			key ^= polyglotRandom[768+i]
		}
	}
	if p.epCapturable() {
		key ^= polyglotRandom[772+p.epSquare%8]
	}
	if p.white {
		key ^= polyglotRandom[780]
	}
	return key
}

// Polyglot only hashes the en passant file when a pawn can actually capture.
func (p *Position) epCapturable() bool {
	if p.epSquare < 0 {
		return false
	}
	pawn, from := byte('p'), p.epSquare+8
	if p.white {
		pawn, from = 'P', p.epSquare-8
	}
	file := p.epSquare % 8
	return (file > 0 && p.board[from-1] == pawn) || (file < 7 && p.board[from+1] == pawn)
}

type bookEntry struct {
	key    uint64
	move   uint16
	weight uint16
}

type Book struct {
	path    string
	entries []bookEntry
}

func LoadBook(path string) (*Book, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data)%16 != 0 {
		return nil, fmt.Errorf("%s: size %d is not a multiple of 16, not a polyglot book", path, len(data))
	}
	entries := make([]bookEntry, len(data)/16)
	for i := range entries {
		e := data[i*16:]
		entries[i] = bookEntry{
			key:    binary.BigEndian.Uint64(e),
			move:   binary.BigEndian.Uint16(e[8:]),
			weight: binary.BigEndian.Uint16(e[10:]),
		}
	}
	slices.SortStableFunc(entries, func(a, b bookEntry) int { return cmp.Compare(a.key, b.key) })
	return &Book{path: path, entries: entries}, nil
}

type BookMove struct {
	Move   string
	Weight int
}

func (b *Book) Moves(p *Position) []BookMove {
	key := p.Key()
	i, _ := slices.BinarySearchFunc(b.entries, key, func(e bookEntry, k uint64) int { return cmp.Compare(e.key, k) })
	var moves []BookMove
	for ; i < len(b.entries) && b.entries[i].key == key; i++ {
		if m, ok := p.decodeMove(b.entries[i].move); ok {
			moves = append(moves, BookMove{Move: m, Weight: int(b.entries[i].weight)})
		}
	}
	return moves
}

func (p *Position) decodeMove(m uint16) (string, bool) {
	to, from, promo := int(m&63), int(m>>6&63), int(m>>12&7)
	piece := p.board[from]
	if !p.own(piece) {
		return "", false
	}
	if lower(piece) == 'k' && (from == 4 || from == 60) && p.own(p.board[to]) && lower(p.board[to]) == 'r' {
		switch to - from {
		case 3:
			to = from + 2
		case -4:
			to = from - 2
		}
	}
	if p.own(p.board[to]) {
		return "", false
	}
	uci := squareName(from) + squareName(to)
	if promo > 0 {
		if promo > 4 || lower(piece) != 'p' {
			return "", false
		}
		uci += string(" nbrq"[promo])
	}
	return uci, true
}

func pickBookMove(moves []BookMove, selection string, minWeight int) (BookMove, bool) {
	moves = slices.DeleteFunc(slices.Clone(moves), func(m BookMove) bool { return m.Weight < minWeight })
	if len(moves) == 0 {
		return BookMove{}, false
	}
	switch selection {
	case "best_move":
		return slices.MaxFunc(moves, func(a, b BookMove) int { return cmp.Compare(a.Weight, b.Weight) }), true
	case "uniform_random":
		return moves[rand.IntN(len(moves))], true
	}
	total := 0
	for _, m := range moves {
		total += m.Weight
	}
	if total == 0 {
		return moves[rand.IntN(len(moves))], true
	}
	r := rand.IntN(total)
	for _, m := range moves {
		if r < m.Weight {
			return m, true
		}
		r -= m.Weight
	}
	return moves[len(moves)-1], true
}

type OpeningBook struct {
	cfg   PolyglotConfig
	books []*Book
}

func LoadOpeningBook(cfg PolyglotConfig) (*OpeningBook, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	ob := &OpeningBook{cfg: cfg}
	for _, path := range cfg.Books {
		b, err := LoadBook(path)
		if err != nil {
			return nil, fmt.Errorf("polyglot book: %w", err)
		}
		ob.books = append(ob.books, b)
	}
	return ob, nil
}

func (ob *OpeningBook) Move(initialFEN string, moves []string) (move, book string, ok bool) {
	if ob == nil || len(moves) > ob.cfg.MaxDepth*2-1 {
		return "", "", false
	}
	p, err := replay(initialFEN, moves)
	if err != nil {
		return "", "", false
	}
	for _, b := range ob.books {
		if m, ok := pickBookMove(b.Moves(p), ob.cfg.Selection, ob.cfg.MinWeight); ok {
			return m.Move, b.path, true
		}
	}
	return "", "", false
}
