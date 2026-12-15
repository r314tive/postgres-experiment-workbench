package benchmarkstudy

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type scheduleReference struct {
	Algorithm string `json:"algorithm"`
	Vectors   []struct {
		Seed         uint64 `json:"seed"`
		Units        int    `json:"units"`
		Orientations string `json:"orientations"`
	} `json:"vectors"`
	Streams []struct {
		Seed   string   `json:"seed"`
		Values []string `json:"values"`
	} `json:"streams"`
}

func loadScheduleReference(t *testing.T) scheduleReference {
	t.Helper()
	file, err := os.Open("testdata/schedule_reference.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var reference scheduleReference
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&reference); err != nil {
		t.Fatal(err)
	}
	if ScheduleAlgorithm != "balanced-unit-orientation-splitmix64-fisher-yates/v1" {
		t.Fatalf("schedule algorithm changed: %q", ScheduleAlgorithm)
	}
	if reference.Algorithm != ScheduleAlgorithm {
		t.Fatalf("reference algorithm changed: %q", reference.Algorithm)
	}
	return reference
}

// These expected schedules come from the committed, standard-library-only
// Python calculation, not from BuildSchedule or a Go reimplementation in tests.
// Cover every supported population for five independently selected seeds.
func TestScheduleIndependentReference(t *testing.T) {
	reference := loadScheduleReference(t)
	seeds := map[uint64]bool{0: true, 1: true, 2: true, 42: true, 9007199254740991: true}
	if len(reference.Vectors) != 5*46 {
		t.Fatalf("reference contains %d schedules, want 230", len(reference.Vectors))
	}
	seen := make(map[string]bool)
	for _, vector := range reference.Vectors {
		name := fmt.Sprintf("seed%d/units%d", vector.Seed, vector.Units)
		if !seeds[vector.Seed] || vector.Units < 5 || vector.Units > 50 || seen[name] {
			t.Fatalf("unexpected or duplicate reference case %s", name)
		}
		seen[name] = true
		t.Run(name, func(t *testing.T) {
			schedule, err := BuildSchedule(reference.Algorithm, vector.Seed, vector.Units)
			if err != nil {
				t.Fatal(err)
			}
			if len(schedule) != vector.Units || len(vector.Orientations) != vector.Units {
				t.Fatalf("incomplete schedule: got %d units, reference %q", len(schedule), vector.Orientations)
			}
			var got strings.Builder
			var countAB, countBA int
			for i, unit := range schedule {
				if unit.Index != i+1 {
					t.Fatalf("position %d carries index %d", i+1, unit.Index)
				}
				switch unit.Orders {
				case [2]string{"AB", "BA"}:
					got.WriteByte('0')
					countAB++
				case [2]string{"BA", "AB"}:
					got.WriteByte('1')
					countBA++
				default:
					t.Fatalf("unit %d is not complete counterbalance: %v", i+1, unit.Orders)
				}
			}
			if got.String() != vector.Orientations {
				t.Fatalf("schedule = %s, independent reference = %s", got.String(), vector.Orientations)
			}
			if countAB-countBA < -1 || countAB-countBA > 1 {
				t.Fatalf("orientation imbalance: AB,BA=%d BA,AB=%d", countAB, countBA)
			}
		})
	}
	for seed := range seeds {
		for units := 5; units <= 50; units++ {
			if !seen[fmt.Sprintf("seed%d/units%d", seed, units)] {
				t.Fatalf("reference missing seed %d, units %d", seed, units)
			}
		}
	}
}

func TestScheduleSplitMix64IndependentReference(t *testing.T) {
	reference := loadScheduleReference(t)
	if len(reference.Streams) != 6 {
		t.Fatalf("reference contains %d streams, want 6", len(reference.Streams))
	}
	seen := map[uint64]bool{}
	expectedSeeds := map[uint64]bool{0: true, 1: true, 2: true, 42: true, 9007199254740991: true, math.MaxUint64: true}
	for _, vector := range reference.Streams {
		seed, err := strconv.ParseUint(vector.Seed, 10, 64)
		if err != nil || !expectedSeeds[seed] || seen[seed] || len(vector.Values) != 8 {
			t.Fatalf("invalid stream reference: %+v, %v", vector, err)
		}
		seen[seed] = true
		rng := splitMix64{state: seed}
		for i, text := range vector.Values {
			want, err := strconv.ParseUint(text, 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			if got := rng.next(); got != want {
				t.Fatalf("seed %d draw %d = %016x, want %016x", seed, i+1, got, want)
			}
		}
	}
}

// Real scheduling bounds are at most 50; random rejection is correspondingly
// very rare. Scripted draws cover both sides of its exact acceptance boundary,
// repeated rejection, modulo edges, and the unsigned-negation wraparound.
func TestScheduleBoundedDrawRejection(t *testing.T) {
	cases := []struct {
		name   string
		bound  uint64
		values []uint64
		want   uint64
	}{
		{"one_zero", 1, []uint64{0}, 0},
		{"one_max", 1, []uint64{math.MaxUint64}, 0},
		{"two_zero", 2, []uint64{0}, 0},
		{"two_max", 2, []uint64{math.MaxUint64}, 1},
		{"three_repeated_rejection", 3, []uint64{0, 0, 1}, 1},
		{"five_wrap", 5, []uint64{0, math.MaxUint64}, 0},
		{"ten_threshold", 10, []uint64{0, 5, 6}, 6},
		{"power_of_two", 16, []uint64{math.MaxUint64}, 15},
		{"large_bound_threshold", 1<<63 + 1, []uint64{0, 1<<63 - 2, 1<<63 - 1}, 1<<63 - 1},
		{"large_bound_max", 1<<63 + 1, []uint64{math.MaxUint64}, 1<<63 - 2},
		{"maximum_bound", math.MaxUint64, []uint64{0, math.MaxUint64}, 0},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			next := func() uint64 {
				if calls >= len(test.values) {
					t.Fatal("bounded draw consumed beyond scripted acceptance")
				}
				value := test.values[calls]
				calls++
				return value
			}
			if got := boundedUint64(next, test.bound); got != test.want || calls != len(test.values) {
				t.Fatalf("bounded(%d) = %d in %d calls, want %d in %d calls", test.bound, got, calls, test.want, len(test.values))
			}
		})
	}
}

func TestScheduleRejectsUnsupportedInputs(t *testing.T) {
	cases := []struct {
		name      string
		algorithm string
		seed      uint64
		units     int
		wantError string
	}{
		{"empty_algorithm", "", 0, 5, "algorithm"},
		{"unknown_algorithm", "balanced-unit-orientation-splitmix64-fisher-yates/v2", 0, 5, "algorithm"},
		{"algorithm_whitespace", ScheduleAlgorithm + " ", 0, 5, "algorithm"},
		{"negative_units", ScheduleAlgorithm, 0, -1, "complete units"},
		{"zero_units", ScheduleAlgorithm, 0, 0, "complete units"},
		{"too_few_units", ScheduleAlgorithm, 0, 4, "complete units"},
		{"too_many_units", ScheduleAlgorithm, 0, 51, "complete units"},
		{"huge_units", ScheduleAlgorithm, 0, math.MaxInt, "complete units"},
		{"unsafe_json_seed", ScheduleAlgorithm, 9007199254740992, 5, "seed"},
		{"maximum_uint64_seed", ScheduleAlgorithm, math.MaxUint64, 5, "seed"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := BuildSchedule(test.algorithm, test.seed, test.units)
			if got != nil || err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("invalid input produced schedule %v, error %v", got, err)
			}
		})
	}
}

func TestScheduleReproducibleAndIndependent(t *testing.T) {
	first, err := BuildSchedule(ScheduleAlgorithm, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := BuildSchedule(ScheduleAlgorithm, 0, 50)
	if err != nil || !reflect.DeepEqual(first, repeated) {
		t.Fatalf("same seed changed schedule: %v", err)
	}
	otherSeed, err := BuildSchedule(ScheduleAlgorithm, 42, 50)
	if err != nil || reflect.DeepEqual(first, otherSeed) {
		t.Fatalf("distinct reference seeds produced same 50-unit schedule: %v", err)
	}
	first[0] = Unit{}
	again, err := BuildSchedule(ScheduleAlgorithm, 0, 50)
	if err != nil || !reflect.DeepEqual(repeated, again) {
		t.Fatalf("mutating a returned schedule affected another call: %v", err)
	}
}
