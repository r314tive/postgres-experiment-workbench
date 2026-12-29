package benchmarkstudy

import (
	"fmt"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
)

// ScheduleAlgorithm is the algorithm named by the shared benchmark-design v2/v3
// randomization contract. BuildSchedule defines its exact consumption order.
const ScheduleAlgorithm = benchmarkdesign.RandomizationAlgorithm

const maximumScheduleSeed uint64 = 1<<53 - 1

// Unit is one complete counterbalance unit. Index is the one-based execution
// position after shuffling, not an identity from the pre-shuffle population.
// Each unit contains two blocks, one in each arm order, hence four individual
// runs and two runs per arm. An offline schedule does not execute those runs.
type Unit struct {
	Index  int       `json:"index"`
	Orders [2]string `json:"orders"`
}

// BuildSchedule deterministically implements
// balanced-unit-orientation-splitmix64-fisher-yates/v1. Its normative steps are:
//
//   - Initialize a SplitMix64 state with seed. All state and mixing arithmetic
//     is unsigned modulo 2^64; next advances by 0x9e3779b97f4a7c15, applies the
//     two xor-shift/multiply mixes below, then the final xor-shift.
//   - Start with floor(units/2) [AB,BA] orientations, followed by floor(units/2)
//     [BA,AB] orientations. For odd units, consume one bounded(2) draw and append
//     [AB,BA] for 0, or [BA,AB] for 1. Even populations consume no extra draw.
//   - A bounded(b) draw discards each next value x less than 2^64 mod b and
//     returns x mod b for the first remaining value. No floating-point or
//     language-library random distributions are involved.
//   - Shuffle with descending Fisher-Yates: for i = units-1 through 1, swap
//     orientation i with bounded(i+1). Indices in this step are zero-based.
//   - Number the shuffled execution positions from 1 through units.
//
// This ensures that the orientation counts differ by at most one. The supported
// population is 5..50 complete units, and seeds are JSON-safe integers 0..2^53-1.
// An unsupported algorithm, population, or seed returns no schedule. This is an
// offline planning operation, not a host qualification or performance verdict.
func BuildSchedule(algorithm string, seed uint64, units int) ([]Unit, error) {
	if algorithm != ScheduleAlgorithm {
		return nil, fmt.Errorf("unsupported study schedule algorithm %q", algorithm)
	}
	if seed > maximumScheduleSeed {
		return nil, fmt.Errorf("study schedule seed must be between 0 and %d", maximumScheduleSeed)
	}
	if units < benchmarkdesign.MinimumUnits || units > benchmarkdesign.MaximumUnits {
		return nil, fmt.Errorf("study schedule requires between %d and %d complete units", benchmarkdesign.MinimumUnits, benchmarkdesign.MaximumUnits)
	}
	rng := splitMix64{state: seed}
	orientations := make([]bool, units)
	for i := units / 2; i < 2*(units/2); i++ {
		orientations[i] = true
	}
	if units%2 != 0 {
		orientations[units-1] = boundedUint64(rng.next, 2) == 1
	}
	for i := units - 1; i > 0; i-- {
		j := int(boundedUint64(rng.next, uint64(i+1)))
		orientations[i], orientations[j] = orientations[j], orientations[i]
	}
	schedule := make([]Unit, units)
	for i, reversed := range orientations {
		orders := [2]string{"AB", "BA"}
		if reversed {
			orders = [2]string{"BA", "AB"}
		}
		schedule[i] = Unit{Index: i + 1, Orders: orders}
	}
	return schedule, nil
}

type splitMix64 struct {
	state uint64
}

func (rng *splitMix64) next() uint64 {
	rng.state += 0x9e3779b97f4a7c15
	z := rng.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// boundedUint64 requires a positive bound. The unsigned negation deliberately
// wraps modulo 2^64, yielding 2^64 mod bound without representing 2^64.
func boundedUint64(next func() uint64, bound uint64) uint64 {
	threshold := -bound % bound
	for {
		value := next()
		if value >= threshold {
			return value % bound
		}
	}
}
