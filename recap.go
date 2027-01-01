package main

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
)

const (
	decisiveScore      = 200
	winningChanceSlope = 0.00368208
	minSwing           = 0.1
)

type evaluation struct {
	ply  int
	info Info
}

func (e evaluation) winningChance() float64 {
	return 1 / (1 + math.Exp(-winningChanceSlope*float64(e.info.Score.Value())))
}

func recap(initialFEN string, moves []string, evals []evaluation, result string, isWhite bool, maxLen int) string {
	if len(evals) == 0 || len(moves) < 2 {
		return ""
	}
	sentences := []string{recapStory(evals, result, isWhite)}
	if swing := recapSwing(initialFEN, moves, evals); swing != "" {
		sentences = append(sentences, swing)
	}
	var nodes []int64
	var depths []int
	for _, e := range evals {
		nodes = append(nodes, e.info.Nodes)
		depths = append(depths, e.info.Depth)
	}
	if n := median(nodes); n > 0 {
		sentences = append(sentences, fmt.Sprintf("Median per move: %s nodes, depth %d.", humanNumber(n), median(depths)))
	}
	text := ""
	for _, s := range sentences {
		if longer := strings.TrimSpace(text + " " + s); len(longer) <= maxLen {
			text = longer
		}
	}
	return text
}

func median[T cmp.Ordered](values []T) T {
	return slices.Sorted(slices.Values(values))[len(values)/2]
}

func recapStory(evals []evaluation, result string, isWhite bool) string {
	sign, state := 0, ""
	switch result {
	case "win":
		sign, state = 1, "winning"
	case "loss":
		sign, state = -1, "losing"
	}
	if !isWhite {
		sign = -sign
	}
	start := len(evals)
	for start > 0 && sign*evals[start-1].info.Score.Value() >= decisiveScore {
		start--
	}
	if start < len(evals) {
		first := evals[start]
		return fmt.Sprintf("I was %s from move %d (%s).", state, first.ply/2+1, first.info.Score)
	}

	byScore := func(a, b evaluation) int { return cmp.Compare(a.info.Score.Value(), b.info.Score.Value()) }
	low := slices.MinFunc(evals, byScore).info.Score.String()
	high := slices.MaxFunc(evals, byScore).info.Score.String()
	if low == high {
		return fmt.Sprintf("My eval stayed at %s.", low)
	}
	return fmt.Sprintf("My eval ranged from %s to %s.", low, high)
}

func recapSwing(initialFEN string, moves []string, evals []evaluation) string {
	after, biggest := 0, 0.0
	for i := 1; i < len(evals); i++ {
		if swing := math.Abs(evals[i].winningChance() - evals[i-1].winningChance()); swing > biggest {
			after, biggest = i, swing
		}
	}
	if biggest < minSwing {
		return ""
	}
	from, to := evals[after-1], evals[after]
	return fmt.Sprintf("Biggest swing: %s to %s after %s.", from.info.Score, to.info.Score, describeMove(initialFEN, moves[:to.ply]))
}

func describeMove(initialFEN string, moves []string) string {
	last := len(moves) - 1
	move := moves[last]
	if p, err := replay(initialFEN, moves[:last]); err == nil {
		if name, err := p.Describe(move); err == nil {
			move = name
		}
	}
	dots := "."
	if last%2 == 1 {
		dots = "..."
	}
	return fmt.Sprintf("%d%s%s", last/2+1, dots, move)
}
